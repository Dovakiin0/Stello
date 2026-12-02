package reconciler

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"stello/internal/compose"
	"stello/internal/crypto"
	"stello/internal/db"
)

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.com",
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, string(out))
	}
}

func TestAutoDiscoverSelectiveRedeployAndSecretChange(t *testing.T) {
	tmp := t.TempDir()
	dataDir := filepath.Join(tmp, "data")
	origin := filepath.Join(tmp, "origin")
	work := filepath.Join(tmp, "work")

	runGit(t, tmp, "init", "--bare", origin)
	runGit(t, tmp, "clone", origin, work)
	runGit(t, work, "checkout", "-b", "main")
	_ = os.MkdirAll(filepath.Join(work, "apps/app-a"), 0o755)
	_ = os.MkdirAll(filepath.Join(work, "apps/app-b"), 0o755)
	_ = os.WriteFile(filepath.Join(work, "apps/app-a/docker-compose.yml"), []byte("services:\n  a:\n    image: alpine:1\n"), 0o644)
	_ = os.WriteFile(filepath.Join(work, "apps/app-b/docker-compose.yml"), []byte("services:\n  b:\n    image: alpine:1\n"), 0o644)
	runGit(t, work, "add", ".")
	runGit(t, work, "commit", "-m", "init")
	runGit(t, work, "push", "-u", "origin", "main")

	d, err := db.Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	v, err := crypto.LoadOrCreateVault(dataDir, "")
	if err != nil {
		t.Fatal(err)
	}

	r := New(dataDir, d, v, nil)
	var mu sync.Mutex
	counts := map[string]int{}
	r.deployFn = func(_ context.Context, opts compose.DeployOptions, w io.Writer) error {
		_, _ = fmt.Fprintf(w, "mock deploy %s\n", opts.Slug)
		mu.Lock()
		counts[opts.Slug]++
		mu.Unlock()
		return nil
	}
	countOf := func(slug string) int {
		mu.Lock()
		defer mu.Unlock()
		return counts[slug]
	}

	repo := &db.Repository{Name: "infra", URL: origin, Branch: "main", AuthType: "none", PollIntervalSec: 60}
	if _, err := d.CreateRepository(repo); err != nil {
		t.Fatal(err)
	}

	// 1. Initial sync auto-discovers and deploys app-a & app-b automatically
	discovered, err := r.SyncRepository(context.Background(), repo.ID, "manual", true)
	if err != nil {
		t.Fatal(err)
	}
	if discovered != 2 {
		t.Fatalf("expected 2 discovered projects, got %d", discovered)
	}
	waitUntil(t, func() bool { return countOf("app-a") == 1 && countOf("app-b") == 1 })

	// 2. Modify ONLY app-a in git -> only app-a redeploys
	_ = os.WriteFile(filepath.Join(work, "apps/app-a/docker-compose.yml"), []byte("services:\n  a:\n    image: alpine:2\n"), 0o644)
	runGit(t, work, "add", ".")
	runGit(t, work, "commit", "-m", "update a")
	runGit(t, work, "push", "origin", "main")

	discovered, err = r.SyncRepository(context.Background(), repo.ID, "git_webhook", false)
	if err != nil || discovered != 0 {
		t.Fatalf("expected 0 newly discovered, got %d err=%v", discovered, err)
	}
	waitUntil(t, func() bool { return countOf("app-a") == 2 })
	time.Sleep(100 * time.Millisecond)
	if countOf("app-b") != 1 {
		t.Fatalf("expected app-b to remain at 1 deploy, got %d", countOf("app-b"))
	}

	// 3. Add brand-new app-c -> auto-discovers and deploys ONLY app-c
	_ = os.MkdirAll(filepath.Join(work, "apps/app-c"), 0o755)
	_ = os.WriteFile(filepath.Join(work, "apps/app-c/docker-compose.yml"), []byte("services:\n  c:\n    image: alpine:1\n"), 0o644)
	runGit(t, work, "add", ".")
	runGit(t, work, "commit", "-m", "add c")
	runGit(t, work, "push", "origin", "main")

	discovered, err = r.SyncRepository(context.Background(), repo.ID, "git_webhook", false)
	if err != nil || discovered != 1 {
		t.Fatalf("expected 1 newly discovered, got %d err=%v", discovered, err)
	}
	waitUntil(t, func() bool { return countOf("app-c") == 1 })
	time.Sleep(100 * time.Millisecond)
	if countOf("app-a") != 2 || countOf("app-b") != 1 {
		t.Fatalf("expected app-a=2, app-b=1; got a=%d b=%d", countOf("app-a"), countOf("app-b"))
	}

	// 4. Secret change on app-b -> only app-b redeploys
	projs, _ := d.ListProjectsByRepo(repo.ID)
	var bID int64
	for _, p := range projs {
		if p.Slug == "app-b" {
			bID = p.ID
		}
	}
	enc, _ := v.Encrypt("secret-val")
	_ = d.UpsertSecret(bID, "API_KEY", enc)
	if err := r.OnSecretsChanged(context.Background(), bID, "API_KEY updated", false); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, func() bool { return countOf("app-b") == 2 })
	if countOf("app-a") != 2 || countOf("app-c") != 1 {
		t.Fatalf("unexpected deploy counts a=%d c=%d", countOf("app-a"), countOf("app-c"))
	}
}

func waitUntil(t *testing.T, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if fn() {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("condition not met before timeout")
}
