package ingress

import (
	"strings"
	"testing"

	"stello/internal/db"
)

func TestServiceAliasAndValidateDomain(t *testing.T) {
	if got := ServiceAlias("nepx-be", "api_v2"); got != "stello-nepx-be-api-v2" {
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
			ProjectSlug:      "nepx-be",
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
		"reverse_proxy unix//etc/caddy/stello.sock",
		"api.example.com {",
		"reverse_proxy stello-nepx-be-be:3000",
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
