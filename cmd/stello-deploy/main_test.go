package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Dovakiin0/Stello/v2/internal/deploy"
)

type stubTransport struct {
	files map[string][]byte
}

func newStubTransport() *stubTransport {
	return &stubTransport{files: make(map[string][]byte)}
}

func (s *stubTransport) ReadFile(p string) ([]byte, error) {
	b, ok := s.files[p]
	if !ok {
		return nil, os.ErrNotExist
	}
	return b, nil
}
func (s *stubTransport) WriteFile(p string, r io.Reader, _ int64) error {
	b, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	s.files[p] = b
	return nil
}
func (s *stubTransport) Remove(p string) error {
	delete(s.files, p)
	return nil
}
func (s *stubTransport) MkdirAll(string) error { return nil }
func (s *stubTransport) Rename(oldPath, newPath string) error {
	s.files[newPath] = s.files[oldPath]
	delete(s.files, oldPath)
	return nil
}
func (s *stubTransport) SupportsConcurrency() bool { return false }
func (s *stubTransport) Close() error              { return nil }

func mapEnv(vals map[string]string) func(string) string {
	return func(k string) string { return vals[k] }
}

func TestCLIVersionAndErrors(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := run(context.Background(), []string{"--version"}, "v1.6.0", cliDeps{
		getenv: mapEnv(nil),
		stdout: &stdout,
		stderr: &stderr,
	})
	if code != 0 || strings.TrimSpace(stdout.String()) != "stello-deploy v1.6.0" {
		t.Fatalf("unexpected --version result: code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}

	// Missing args must exit non-zero without dialing.
	stdout.Reset()
	stderr.Reset()
	dialed := false
	code = run(context.Background(), []string{"./dist"}, "v1.6.0", cliDeps{
		getenv: mapEnv(map[string]string{"STELLO_HOST": "h", "STELLO_USER": "u", "STELLO_PASSWORD": "p"}),
		dial: func(deploy.Config, io.Writer) (deploy.Transport, error) {
			dialed = true
			return nil, nil
		},
		stdout: &stdout,
		stderr: &stderr,
	})
	if code == 0 || dialed {
		t.Fatalf("expected non-zero exit without dialing, code=%d dialed=%v", code, dialed)
	}

	// Missing STELLO_HOST/STELLO_USER must exit non-zero without dialing.
	stderr.Reset()
	code = run(context.Background(), []string{"./dist", "/app"}, "v1.6.0", cliDeps{
		getenv: mapEnv(map[string]string{"STELLO_USER": "u", "STELLO_PASSWORD": "p"}),
		dial: func(deploy.Config, io.Writer) (deploy.Transport, error) {
			dialed = true
			return nil, nil
		},
		stdout: &stdout,
		stderr: &stderr,
	})
	if code == 0 || dialed || !strings.Contains(stderr.String(), "STELLO_HOST") {
		t.Fatalf("expected STELLO_HOST error without dialing, code=%d stderr=%q", code, stderr.String())
	}

	// Invalid protocol
	stderr.Reset()
	code = run(context.Background(), []string{"./dist", "/app", "--protocol", "scp"}, "v1.6.0", cliDeps{
		getenv: mapEnv(map[string]string{"STELLO_HOST": "h", "STELLO_USER": "u", "STELLO_PASSWORD": "p"}),
		stdout: &stdout,
		stderr: &stderr,
	})
	if code == 0 || !strings.Contains(stderr.String(), "sftp, ftps, ftp") {
		t.Fatalf("expected invalid protocol error, code=%d stderr=%q", code, stderr.String())
	}
}

func TestCLIFlagsAfterPositionalsAndEndToEnd(t *testing.T) {
	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "server.js"), []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(src, "node_modules"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "node_modules", "x.js"), []byte("skip"), 0o644); err != nil {
		t.Fatal(err)
	}

	stub := newStubTransport()
	var gotCfg deploy.Config
	var stdout, stderr bytes.Buffer

	code := run(context.Background(), []string{
		src,
		"/home/user/app",
		"--protocol", "ftps",
		"--exclude", "node_modules",
		"--delete",
		"--restart",
	}, "v1.6.0", cliDeps{
		getenv: mapEnv(map[string]string{
			"STELLO_HOST":     "ftp.example.com",
			"STELLO_USER":     "cpaneluser",
			"STELLO_PASSWORD": "secret",
			"STELLO_PORT":     "2121",
		}),
		dial: func(cfg deploy.Config, _ io.Writer) (deploy.Transport, error) {
			gotCfg = cfg
			return stub, nil
		},
		stdout: &stdout,
		stderr: &stderr,
	})
	if code != 0 {
		t.Fatalf("expected exit 0, got %d (stderr: %s)", code, stderr.String())
	}
	if gotCfg.Protocol != deploy.ProtocolFTPS || gotCfg.Port != 2121 {
		t.Fatalf("unexpected dial config: %+v", gotCfg)
	}
	if _, ok := stub.files["/home/user/app/server.js"]; !ok {
		t.Fatalf("expected server.js to be uploaded")
	}
	if _, ok := stub.files["/home/user/app/node_modules/x.js"]; ok {
		t.Fatalf("expected node_modules/x.js to be excluded")
	}
	if _, ok := stub.files["/home/user/app/tmp/restart.txt"]; !ok {
		t.Fatalf("expected tmp/restart.txt to be written")
	}
	if _, ok := stub.files["/home/user/app/"+deploy.ManifestFilename]; !ok {
		t.Fatalf("expected manifest to be written")
	}
}
