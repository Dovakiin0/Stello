package compose

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseServicesAndBuildOverride(t *testing.T) {
	yml := []byte(`
services:
  worker:
    image: busybox
  api:
    image: golang:1.26
`)
	svcs, err := ParseServices(yml)
	if err != nil {
		t.Fatalf("ParseServices: %v", err)
	}
	if len(svcs) != 2 || svcs[0] != "api" || svcs[1] != "worker" {
		t.Fatalf("unexpected services: %v", svcs)
	}

	out, err := BuildOverrideYAML("my-app", "abc1234", svcs, []string{"STRIPE_KEY", "DB_PASS"})
	if err != nil {
		t.Fatalf("BuildOverrideYAML: %v", err)
	}
	s := string(out)
	if !strings.Contains(s, "DB_PASS") || !strings.Contains(s, "STRIPE_KEY") {
		t.Fatalf("expected secret keys in override:\n%s", s)
	}
	if strings.Contains(s, "=") {
		t.Fatalf("override YAML must never contain key=value assignments:\n%s", s)
	}
}

func TestSecretScrubberChunked(t *testing.T) {
	var buf bytes.Buffer
	scrubber := NewSecretScrubber(&buf, map[string]string{
		"SHORT": "abc", // < 4 chars, ignored
		"PASS":  "supersecret123",
		"SUB":   "secret",
	})

	chunks := []string{"token is sup", "ersecret123 and ", "also secret ok"}
	for _, c := range chunks {
		if _, err := scrubber.Write([]byte(c)); err != nil {
			t.Fatal(err)
		}
	}
	if err := scrubber.Flush(); err != nil {
		t.Fatal(err)
	}

	got := buf.String()
	want := "token is [REDACTED] and also [REDACTED] ok"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestParseComposePSJSON(t *testing.T) {
	ndjson := []byte("{\"Service\":\"api\",\"Name\":\"app-api-1\",\"State\":\"running\",\"Health\":\"healthy\"}\n{\"Service\":\"db\",\"Name\":\"app-db-1\",\"State\":\"running\",\"Health\":\"\"}\n")
	res1, err := parseComposePSJSON(ndjson)
	if err != nil || len(res1) != 2 || res1[0].Service != "api" {
		t.Fatalf("ndjson parse failed: %+v err=%v", res1, err)
	}

	arr := []byte(`[{"Service":"web","Name":"app-web-1","State":"exited","Health":""}]`)
	res2, err := parseComposePSJSON(arr)
	if err != nil || len(res2) != 1 || res2[0].State != "exited" {
		t.Fatalf("array parse failed: %+v err=%v", res2, err)
	}
}

func TestExtractEnvRefs(t *testing.T) {
	yml := []byte(`
services:
  api:
    image: app:${TAG:-latest}
    environment:
      - DATABASE_URL=${DATABASE_URL}
      - PORT=${PORT:-8080}
      - ESCAPED=$$NOT_A_VAR
      - DUP=${DATABASE_URL:?missing db}
`)
	got := ExtractEnvRefs(yml)
	want := []string{"DATABASE_URL", "PORT", "TAG"}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
}

func TestWriteEphemeralDockerConfig(t *testing.T) {
	t.Setenv("DOCKER_CONFIG", t.TempDir())

	dir, err := writeEphemeralDockerConfig([]RegistryAuth{
		{Server: "https://ghcr.io/", Username: "octocat", Password: "pat_123"},
		{Server: "docker.io", Username: "hubuser", Password: "hubpass"},
	})
	if err != nil {
		t.Fatalf("writeEphemeralDockerConfig: %v", err)
	}
	defer func() { _ = os.RemoveAll(dir) }()

	cfgPath := filepath.Join(dir, "config.json")
	info, err := os.Stat(cfgPath)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 config.json, err=%v mode=%o", err, info.Mode().Perm())
	}

	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	var parsed struct {
		Auths map[string]struct {
			Auth string `json:"auth"`
		} `json:"auths"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatal(err)
	}
	if parsed.Auths["ghcr.io"].Auth != base64.StdEncoding.EncodeToString([]byte("octocat:pat_123")) {
		t.Fatalf("unexpected ghcr auth: %+v", parsed.Auths)
	}
	if parsed.Auths["https://index.docker.io/v1/"].Auth != base64.StdEncoding.EncodeToString([]byte("hubuser:hubpass")) {
		t.Fatalf("unexpected docker.io auth: %+v", parsed.Auths)
	}
}

func TestParseContainerNames(t *testing.T) {
	yml := []byte(`
services:
  be:
    image: ghcr.io/org/app-be:latest
    container_name: /app-be
  fe:
    image: ghcr.io/org/app-fe:latest
    container_name: app-fe
  worker:
    image: alpine
`)
	got, err := ParseContainerNames(yml)
	if err != nil {
		t.Fatalf("ParseContainerNames: %v", err)
	}
	if len(got) != 2 || got[0] != "app-be" || got[1] != "app-fe" {
		t.Fatalf("got %v, want [app-be app-fe]", got)
	}
}

func TestServiceLogsRejectsFlagInjection(t *testing.T) {
	if _, err := ServiceLogs(context.Background(), "demo", "--follow", 50); err == nil {
		t.Fatalf("expected invalid service name error for leading '-'")
	}
	if _, err := ServiceLogs(context.Background(), "demo", "api;rm", 50); err == nil {
		t.Fatalf("expected invalid service name error for shell metacharacter")
	}
}

func TestParseImageRepos(t *testing.T) {
	yml := []byte(`
services:
  be:
    image: ghcr.io/example/app-be:d1a6f5b
  fe:
    image: ghcr.io/example/app-fe:0cf326e@sha256:abcdef
  reg:
    image: localhost:5000/org/svc:v2
  reg_untagged:
    image: localhost:5000/org/other
  tagvar:
    image: ghcr.io/org/worker:${TAG:-latest}
  db:
    image: postgres:18-alpine
  plain:
    image: alpine
  dyn:
    image: ${REGISTRY}/org/app:v1
`)
	got, err := ParseImageRepos(yml)
	if err != nil {
		t.Fatalf("ParseImageRepos: %v", err)
	}
	want := []string{
		"alpine",
		"ghcr.io/example/app-be",
		"ghcr.io/example/app-fe",
		"ghcr.io/org/worker",
		"localhost:5000/org/other",
		"localhost:5000/org/svc",
		"postgres",
	}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
}

func TestSelectUnusedImages(t *testing.T) {
	raw := []byte(`sha256:aaa111|ghcr.io/example/app-be:d1a6f5b
sha256:aaa111|ghcr.io/example/app-be:latest
sha256:bbb222|ghcr.io/example/app-be:0935812
sha256:ccc333|ghcr.io/example/app-be:0cf326e
sha256:ddd444|ghcr.io/example/app-be:<none>
sha256:bbb222|ghcr.io/example/app-be:0935812
`)
	used := map[string]bool{
		"sha256:aaa111": true,
	}
	got := selectUnusedImages(raw, used)
	want := []string{
		"ghcr.io/example/app-be:0935812",
		"ghcr.io/example/app-be:0cf326e",
		"sha256:ddd444",
	}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
}

func TestIsConflictingStelloContainer(t *testing.T) {
	yml := []byte(`
services:
  web-fe:
    container_name: /web-fe
    image: alpine
`)
	svcs, err := ParseContainerServices(yml)
	if err != nil || svcs["web-fe"] != "web-fe" {
		t.Fatalf("ParseContainerServices: %+v err=%v", svcs, err)
	}

	cases := []struct {
		name                             string
		managed, eProj, eSvc, tProj, tSvc string
		want                             bool
	}{
		{"same project same service", "true", "web-fe", "web-fe", "web-fe", "web-fe", false},
		{"same project renamed service", "true", "web-fe", "web", "web-fe", "web-fe", true},
		{"different project", "true", "old-stack", "web-fe", "web-fe", "web-fe", true},
		{"unmanaged container", "false", "web-fe", "web", "web-fe", "web-fe", false},
		{"missing managed label", "", "other", "web", "web-fe", "web-fe", false},
	}
	for _, tc := range cases {
		if got := isConflictingStelloContainer(tc.managed, tc.eProj, tc.eSvc, tc.tProj, tc.tSvc); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestBuildOverrideYAMLWithIngress(t *testing.T) {
	yml := []byte(`
services:
  api:
    image: alpine
  web:
    image: nginx
    networks:
      - frontend
  worker:
    image: alpine
    networks:
      backend: {}
`)
	svcNets, err := ParseServiceNetworks(yml)
	if err != nil {
		t.Fatalf("ParseServiceNetworks: %v", err)
	}
	if len(svcNets["api"]) != 0 || len(svcNets["web"]) != 1 || svcNets["web"][0] != "frontend" || svcNets["worker"][0] != "backend" {
		t.Fatalf("unexpected svcNets: %+v", svcNets)
	}

	out, err := BuildOverrideYAMLWithIngress(
		"demo", "abc123",
		[]string{"api", "web", "worker"},
		[]string{"SECRET_A"},
		"stello_ingress",
		map[string]string{
			"api": "stello-demo-api",
			"web": "stello-demo-web",
		},
		svcNets,
	)
	if err != nil {
		t.Fatalf("BuildOverrideYAMLWithIngress: %v", err)
	}
	s := string(out)
	for _, want := range []string{
		"stello-demo-api",
		"stello-demo-web",
		"default:",
		"frontend:",
		"stello_ingress:",
		"external: true",
	} {
		if !strings.Contains(s, want) {
			t.Fatalf("expected %q in override yaml:\n%s", want, s)
		}
	}
}
