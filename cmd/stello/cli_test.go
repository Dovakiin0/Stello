package main

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestHandleCLI_VersionAndHelp(t *testing.T) {
	var stdout, stderr bytes.Buffer
	deps := defaultCLIDeps()
	deps.stdout = &stdout
	deps.stderr = &stderr

	if handled, code := handleCLI([]string{"version"}, "v1.4.5", deps); !handled || code != 0 {
		t.Fatalf("version: got (%v, %d), want (true, 0)", handled, code)
	}
	if got := strings.TrimSpace(stdout.String()); got != "stello v1.4.5" {
		t.Fatalf("version output: got %q, want %q", got, "stello v1.4.5")
	}

	stdout.Reset()
	if handled, code := handleCLI([]string{"--help"}, "v1.4.5", deps); !handled || code != 0 {
		t.Fatalf("--help: got (%v, %d), want (true, 0)", handled, code)
	}
	if !strings.Contains(stdout.String(), "upgrade") {
		t.Fatalf("expected upgrade in help output, got %q", stdout.String())
	}

	stderr.Reset()
	if handled, code := handleCLI([]string{"bogus"}, "v1.4.5", deps); !handled || code != 2 {
		t.Fatalf("unknown cmd: got (%v, %d), want (true, 2)", handled, code)
	}
	if !strings.Contains(stderr.String(), `unknown command "bogus"`) {
		t.Fatalf("unexpected stderr for unknown cmd: %q", stderr.String())
	}

	if handled, _ := handleCLI([]string{"--data-dir", "./data"}, "v1.4.5", deps); handled {
		t.Fatalf("expected server flags to pass through to config.Load")
	}
}

func TestRunUpgrade_HelpAndNonLinux(t *testing.T) {
	var stdout, stderr bytes.Buffer
	deps := defaultCLIDeps()
	deps.goos = "windows"
	deps.stdout = &stdout
	deps.stderr = &stderr

	if err := runUpgrade(context.Background(), []string{"--help"}, deps); err != nil {
		t.Fatalf("upgrade --help failed: %v", err)
	}
	if !strings.Contains(stdout.String(), "--allow-unverified") {
		t.Fatalf("expected flags in upgrade help, got %q", stdout.String())
	}

	err := runUpgrade(context.Background(), nil, deps)
	if err == nil || !strings.Contains(err.Error(), "only supported on Linux") {
		t.Fatalf("expected Linux error on windows, got %v", err)
	}
}

func TestRunUpgrade_ExecutesScriptWithAndWithoutSudo(t *testing.T) {
	const scriptContent = "#!/usr/bin/env bash\necho ok\n"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, scriptContent)
	}))
	defer srv.Close()

	// Point updateScriptURL? Test via round-tripper so defaultUpdateScriptURL resolves to our mock server.
	mockClient := &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			if req.URL.String() != defaultUpdateScriptURL {
				t.Fatalf("unexpected script URL: %s", req.URL.String())
			}
			return srv.Client().Get(srv.URL)
		}),
	}

	for _, tc := range []struct {
		name     string
		euid     int
		args     []string
		wantCmd  string
		wantArgs []string
	}{
		{
			name:     "non-root uses sudo",
			euid:     1000,
			args:     []string{"--version", "v1.5.0", "--force"},
			wantCmd:  "sudo",
			wantArgs: []string{"bash", "<tmp>", "--version", "v1.5.0", "--force"},
		},
		{
			name:     "root skips sudo",
			euid:     0,
			args:     []string{"-f", "--allow-unverified"},
			wantCmd:  "bash",
			wantArgs: []string{"<tmp>", "--force", "--allow-unverified"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var gotName string
			var gotArgs []string
			var gotScript []byte
			var stdout, stderr bytes.Buffer

			deps := cliDeps{
				goos:       "linux",
				geteuid:    func() int { return tc.euid },
				getenv:     func(string) string { return "" },
				httpClient: mockClient,
				stdin:      strings.NewReader(""),
				stdout:     &stdout,
				stderr:     &stderr,
				runCmd: func(ctx context.Context, name string, args []string, stdin io.Reader, out, errOut io.Writer) error {
					gotName = name
					gotArgs = append([]string(nil), args...)
					scriptIdx := 0
					if name == "sudo" {
						scriptIdx = 1
					}
					var err error
					gotScript, err = os.ReadFile(args[scriptIdx])
					if err != nil {
						t.Fatalf("read temp script: %v", err)
					}
					return nil
				},
			}

			if err := runUpgrade(context.Background(), tc.args, deps); err != nil {
				t.Fatalf("runUpgrade failed: %v", err)
			}
			if gotName != tc.wantCmd {
				t.Fatalf("cmd: got %q, want %q", gotName, tc.wantCmd)
			}
			if string(gotScript) != scriptContent {
				t.Fatalf("script content: got %q, want %q", string(gotScript), scriptContent)
			}
			if len(gotArgs) != len(tc.wantArgs) {
				t.Fatalf("args len: got %v, want %v", gotArgs, tc.wantArgs)
			}
			for i := range gotArgs {
				if tc.wantArgs[i] == "<tmp>" {
					if !strings.Contains(gotArgs[i], "stello-update-") {
						t.Fatalf("expected temp file path at index %d, got %q", i, gotArgs[i])
					}
					continue
				}
				if gotArgs[i] != tc.wantArgs[i] {
					t.Fatalf("arg[%d]: got %q, want %q", i, gotArgs[i], tc.wantArgs[i])
				}
			}
		})
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}
