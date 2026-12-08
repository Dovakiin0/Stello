package git

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func runLocalGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.com",
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
}

func TestSyncListAndSelectiveHash(t *testing.T) {
	tmp := t.TempDir()
	origin := filepath.Join(tmp, "origin")
	work := filepath.Join(tmp, "work")
	dest := filepath.Join(tmp, "cloned")

	runLocalGit(t, tmp, "init", "--bare", origin)
	runLocalGit(t, tmp, "clone", origin, work)
	runLocalGit(t, work, "checkout", "-b", "main")

	if err := os.MkdirAll(filepath.Join(work, "apps/api"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(work, "apps/web"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "apps/api/docker-compose.yml"), []byte("services:\n  api:\n    image: alpine:1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "apps/web/docker-compose.yml"), []byte("services:\n  web:\n    image: nginx:1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runLocalGit(t, work, "add", ".")
	runLocalGit(t, work, "commit", "-m", "initial commit")
	runLocalGit(t, work, "push", "-u", "origin", "main")

	ctx := context.Background()
	sha1, msg1, err := SyncRepo(ctx, dest, origin, "main", Auth{Type: "none"})
	if err != nil {
		t.Fatalf("SyncRepo 1: %v", err)
	}
	if sha1 == "" || msg1 != "initial commit" {
		t.Fatalf("unexpected sha=%q msg=%q", sha1, msg1)
	}

	remoteSHA, err := LSRemote(ctx, origin, "main", Auth{Type: "none"})
	if err != nil || remoteSHA != sha1 {
		t.Fatalf("LSRemote got %q want %q err=%v", remoteSHA, sha1, err)
	}

	files, err := ListComposeFiles(dest)
	if err != nil || len(files) != 2 {
		t.Fatalf("ListComposeFiles got %v err=%v", files, err)
	}

	apiHash1, err := HashProjectFiles(dest, "apps/api/docker-compose.yml", "apps/api")
	if err != nil {
		t.Fatal(err)
	}
	webHash1, err := HashProjectFiles(dest, "apps/web/docker-compose.yml", "apps/web")
	if err != nil {
		t.Fatal(err)
	}

	// Modify only apps/api
	if err := os.WriteFile(filepath.Join(work, "apps/api/docker-compose.yml"), []byte("services:\n  api:\n    image: alpine:2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runLocalGit(t, work, "add", ".")
	runLocalGit(t, work, "commit", "-m", "bump api")
	runLocalGit(t, work, "push", "origin", "main")

	sha2, msg2, err := SyncRepo(ctx, dest, origin, "main", Auth{Type: "none"})
	if err != nil {
		t.Fatalf("SyncRepo 2: %v", err)
	}
	if sha2 == sha1 || msg2 != "bump api" {
		t.Fatalf("unexpected sha2=%q msg2=%q", sha2, msg2)
	}

	apiHash2, err := HashProjectFiles(dest, "apps/api/docker-compose.yml", "apps/api")
	if err != nil {
		t.Fatal(err)
	}
	webHash2, err := HashProjectFiles(dest, "apps/web/docker-compose.yml", "apps/web")
	if err != nil {
		t.Fatal(err)
	}

	if apiHash1 == apiHash2 {
		t.Fatalf("expected api hash to change after edit")
	}
	if webHash1 != webHash2 {
		t.Fatalf("expected web hash to stay unchanged")
	}

	if _, err := SafePath(dest, "../../etc/passwd"); err == nil {
		t.Fatalf("expected path traversal error")
	}
}

func TestRelativeRepoDirListAndHash(t *testing.T) {
	tmp := t.TempDir()
	relRepo := filepath.Join("data", "repos", "1")
	fullApp := filepath.Join(tmp, relRepo, "apps", "app-be")
	if err := os.MkdirAll(fullApp, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fullApp, "docker-compose.yml"), []byte("services:\n  api:\n    image: alpine:latest\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	t.Chdir(tmp)

	files, err := ListComposeFiles(relRepo)
	if err != nil || len(files) != 1 || files[0] != "apps/app-be/docker-compose.yml" {
		t.Fatalf("ListComposeFiles relative got %v err=%v", files, err)
	}
	h, err := HashProjectFiles(relRepo, "apps/app-be/docker-compose.yml", "apps/app-be")
	if err != nil || h == "" {
		t.Fatalf("HashProjectFiles relative got %q err=%v", h, err)
	}
}

func TestValidateGitArgsAndSymlinkSafePath(t *testing.T) {
	ctx := context.Background()
	for _, badURL := range []string{
		"--upload-pack=touch /tmp/pwn",
		"ext::sh -c touch% /tmp/pwn",
		"fd::17/foo",
		"https://example.com/repo.git\n--upload-pack=x",
	} {
		if _, err := LSRemote(ctx, badURL, "main", Auth{Type: "none"}); err == nil {
			t.Fatalf("expected error for dangerous url %q", badURL)
		}
	}
	if _, _, err := SyncRepo(ctx, t.TempDir(), "https://example.com/repo.git", "--branch", Auth{Type: "none"}); err == nil {
		t.Fatalf("expected error for leading '-' branch")
	}

	if got := scrubGitOutput("fatal: could not read from https://user:supersecret@github.com/org/repo.git"); strings.Contains(got, "supersecret") {
		t.Fatalf("expected credentials scrubbed, got %q", got)
	}
	t.Setenv("STELLO_MASTER_KEY", "should-not-leak")
	for _, kv := range sanitizedGitEnv() {
		if strings.HasPrefix(kv, "STELLO_") {
			t.Fatalf("expected STELLO_* stripped from git env, got %q", kv)
		}
	}

	tmp := t.TempDir()
	repo := filepath.Join(tmp, "repo")
	outside := filepath.Join(tmp, "secret.txt")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outside, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(repo, "docker-compose.yml")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlinks unavailable in this environment: %v", err)
	}
	if _, err := SafePath(repo, "docker-compose.yml"); err == nil {
		t.Fatalf("expected SafePath to reject symlink escaping repo")
	}
}
