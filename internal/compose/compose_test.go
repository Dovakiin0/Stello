package compose

import (
	"bytes"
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
