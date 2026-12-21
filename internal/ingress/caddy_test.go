package ingress

import (
	"strings"
	"testing"

	"github.com/Dovakiin0/Stello/v2/internal/db"
)

func TestServiceAliasAndValidateDomain(t *testing.T) {
	if got := ServiceAlias("demo-be", "api_v2"); got != "stello-demo-be-api-v2" {
		t.Fatalf("unexpected alias: %q", got)
	}

	valid := []string{
		"ops.example.com",
		"api.sub.example.co.uk",
		"*.apps.example.com",
		"example.com:8443",
		"localhost",
	}
	for _, d := range valid {
		if err := ValidateDomain(d); err != nil {
			t.Errorf("expected %q to be valid, got %v", d, err)
		}
	}

	invalid := []string{
		"",
		"http://ops.example.com",
		"ops.example.com/path",
		"bad domain.com",
		"bad{brace}.com",
		"singlelabel",
		"ops.example.com:99999",
	}
	for _, d := range invalid {
		if err := ValidateDomain(d); err == nil {
			t.Errorf("expected %q to be rejected", d)
		}
	}
}

func TestRenderCaddyfile(t *testing.T) {
	placeholder := RenderCaddyfile(&db.IngressConfig{Enabled: true}, nil)
	if !strings.Contains(placeholder, ":80 {") {
		t.Fatalf("expected placeholder block when no routes configured:\n%s", placeholder)
	}

	cfg := &db.IngressConfig{
		Enabled:         true,
		DashboardDomain: "ops.example.com",
		ACMEEmail:       "ops@example.com",
		CustomGlobal:    "servers {\n\tprotocols h1 h2\n}",
		CustomRaw:       "cdn.example.com {\n\trespond \"ok\" 200\n}",
	}
	routes := []db.Route{
		{
			Domain:           "api.example.com",
			ProjectSlug:      "demo-be",
			ServiceName:      "be",
			TargetPort:       3000,
			CustomDirectives: "encode zstd gzip\nrequest_body {\n\tmax_size 25MB\n}",
		},
	}

	got := RenderCaddyfile(cfg, routes)
	checks := []string{
		"email ops@example.com",
		"protocols h1 h2",
		"ops.example.com {",
		"reverse_proxy unix//run/stello/stello.sock",
		"api.example.com {",
		"reverse_proxy stello-demo-be-be:3000",
		"encode zstd gzip",
		"cdn.example.com {",
	}
	for _, sub := range checks {
		if !strings.Contains(got, sub) {
			t.Fatalf("expected Caddyfile to contain %q, got:\n%s", sub, got)
		}
	}
	if strings.Contains(got, "respond \"Stello ingress active") {
		t.Fatalf("unexpected placeholder block when routes are present:\n%s", got)
	}
}

func TestValidateACMEEmailAndPaths(t *testing.T) {
	if err := ValidateACMEEmail(""); err != nil {
		t.Fatalf("expected empty email allowed, got %v", err)
	}
	if err := ValidateACMEEmail("ops@example.com"); err != nil {
		t.Fatalf("expected valid email allowed, got %v", err)
	}
	bad := []string{
		"ops@example.com\nadmin off",
		"ops@example.com { respond 200 }",
		"\"Ops\" <ops@example.com>",
		"not-an-email",
	}
	for _, e := range bad {
		if err := ValidateACMEEmail(e); err == nil {
			t.Errorf("expected ACME email %q to be rejected", e)
		}
	}
	m := New("/var/lib/stello", nil)
	if m.ConfDir() != "/var/lib/stello/caddy/conf" || m.RunDir() != "/var/lib/stello/caddy/run" || m.WWWDir() != "/var/lib/stello/caddy/www" {
		t.Fatalf("unexpected caddy dirs: conf=%s run=%s www=%s", m.ConfDir(), m.RunDir(), m.WWWDir())
	}
	if m.SocketPath() != "/var/lib/stello/caddy/run/stello.sock" {
		t.Fatalf("unexpected socket path: %s", m.SocketPath())
	}
}
