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

	"github.com/Dovakiin0/Stello/v2/internal/compose"
	"github.com/Dovakiin0/Stello/v2/internal/crypto"
	"github.com/Dovakiin0/Stello/v2/internal/db"
	"github.com/Dovakiin0/Stello/v2/internal/git"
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

func TestAutoDiscoverPruneAndSelectiveRedeploy(t *testing.T) {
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
	events := []string{}
	r.deployFn = func(_ context.Context, opts compose.DeployOptions, w io.Writer) error {
		_, _ = fmt.Fprintf(w, "mock deploy %s\n", opts.Slug)
		mu.Lock()
		counts[opts.Slug]++
		events = append(events, "deploy:"+opts.Slug)
		mu.Unlock()
		return nil
	}
	r.downFn = func(_ context.Context, slug, _ string) error {
		mu.Lock()
		events = append(events, "down:"+slug)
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
	res, err := r.SyncRepository(context.Background(), repo.ID, "manual", true)
	if err != nil || res.Discovered != 2 || res.Pruned != 0 {
		t.Fatalf("unexpected res=%+v err=%v", res, err)
	}
	waitUntil(t, func() bool { return countOf("app-a") == 1 && countOf("app-b") == 1 })

	// 2. Modify ONLY app-a in git -> only app-a redeploys
	_ = os.WriteFile(filepath.Join(work, "apps/app-a/docker-compose.yml"), []byte("services:\n  a:\n    image: alpine:2\n"), 0o644)
	runGit(t, work, "add", ".")
	runGit(t, work, "commit", "-m", "update a")
	runGit(t, work, "push", "origin", "main")

	res, err = r.SyncRepository(context.Background(), repo.ID, "git_webhook", false)
	if err != nil || res.Discovered != 0 || res.Pruned != 0 {
		t.Fatalf("unexpected res=%+v err=%v", res, err)
	}
	waitUntil(t, func() bool { return countOf("app-a") == 2 })
	time.Sleep(100 * time.Millisecond)
	if countOf("app-b") != 1 {
		t.Fatalf("expected app-b to remain at 1 deploy, got %d", countOf("app-b"))
	}

	// 3. Split app-a into app-a-be and app-a-fe (deleting apps/app-a)
	mu.Lock()
	events = nil
	mu.Unlock()
	_ = os.RemoveAll(filepath.Join(work, "apps/app-a"))
	_ = os.MkdirAll(filepath.Join(work, "apps/app-a-be"), 0o755)
	_ = os.MkdirAll(filepath.Join(work, "apps/app-a-fe"), 0o755)
	_ = os.WriteFile(filepath.Join(work, "apps/app-a-be/docker-compose.yml"), []byte("services:\n  be:\n    image: alpine:1\n"), 0o644)
	_ = os.WriteFile(filepath.Join(work, "apps/app-a-fe/docker-compose.yml"), []byte("services:\n  fe:\n    image: alpine:1\n"), 0o644)
	runGit(t, work, "add", "-A")
	runGit(t, work, "commit", "-m", "split app-a")
	runGit(t, work, "push", "origin", "main")

	res, err = r.SyncRepository(context.Background(), repo.ID, "git_webhook", false)
	if err != nil || res.Pruned != 1 || res.Discovered != 2 {
		t.Fatalf("expected Pruned=1 Discovered=2, got %+v err=%v", res, err)
	}
	waitUntil(t, func() bool { return countOf("app-a-be") == 1 && countOf("app-a-fe") == 1 })
	time.Sleep(100 * time.Millisecond)
	if countOf("app-b") != 1 {
		t.Fatalf("expected app-b to remain untouched at 1, got %d", countOf("app-b"))
	}

	mu.Lock()
	firstEvent := ""
	if len(events) > 0 {
		firstEvent = events[0]
	}
	mu.Unlock()
	if firstEvent != "down:app-a" {
		t.Fatalf("expected down:app-a to run BEFORE deploying split apps, events=%v", events)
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
	bProj, _ := d.GetProject(bID)
	if bProj.SyncStatus != "out_of_sync" {
		t.Fatalf("expected app-b to be marked out_of_sync after secret change, got %q", bProj.SyncStatus)
	}
	if countOf("app-b") != 1 {
		t.Fatalf("expected secret change with deployNow=false not to trigger redeploy, got count=%d", countOf("app-b"))
	}
	// Explicit resync (deployNow=true) triggers deploy only on app-b.
	if err := r.OnSecretsChanged(context.Background(), bID, "API_KEY updated", true); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, func() bool { return countOf("app-b") == 2 })
}

func TestStartupReconcileHealsSplitAndFailedApp(t *testing.T) {
	tmp := t.TempDir()
	dataDir := filepath.Join(tmp, "data")
	origin := filepath.Join(tmp, "origin")
	work := filepath.Join(tmp, "work")

	runGit(t, tmp, "init", "--bare", origin)
	runGit(t, tmp, "clone", origin, work)
	runGit(t, work, "checkout", "-b", "main")
	_ = os.MkdirAll(filepath.Join(work, "apps/old-stack"), 0o755)
	_ = os.WriteFile(filepath.Join(work, "apps/old-stack/docker-compose.yml"), []byte("services:\n  be:\n    container_name: split-be\n    image: alpine:1\n"), 0o644)
	runGit(t, work, "add", ".")
	runGit(t, work, "commit", "-m", "init old-stack")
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

	r1 := New(dataDir, d, v, nil)
	r1.deployFn = func(_ context.Context, _ compose.DeployOptions, _ io.Writer) error { return nil }
	r1.downFn = func(_ context.Context, _, _ string) error { return nil }

	repo := &db.Repository{Name: "infra", URL: origin, Branch: "main", AuthType: "none", PollIntervalSec: 0}
	if _, err := d.CreateRepository(repo); err != nil {
		t.Fatal(err)
	}
	if _, err := r1.SyncRepository(context.Background(), repo.ID, "manual", true); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, func() bool {
		projs, err := d.ListProjectsByRepo(repo.ID)
		return err == nil && len(projs) == 1 && projs[0].SyncStatus == "synced"
	})

	// Push split commit that removes old-stack and adds split-be.
	_ = os.RemoveAll(filepath.Join(work, "apps/old-stack"))
	_ = os.MkdirAll(filepath.Join(work, "apps/split-be"), 0o755)
	_ = os.WriteFile(filepath.Join(work, "apps/split-be/docker-compose.yml"), []byte("services:\n  split-be:\n    container_name: split-be\n    image: alpine:1\n"), 0o644)
	runGit(t, work, "add", "-A")
	runGit(t, work, "commit", "-m", "split split-be")
	runGit(t, work, "push", "origin", "main")

	// Simulate pre-upgrade server state: local clone + LastCommitSHA are already at HEAD,
	// old-stack was never pruned, and split-be is stuck in failed state with empty LastDeployedHash.
	newSHA, newMsg, err := git.SyncRepo(context.Background(), r1.RepoDir(repo.ID), origin, "main", git.Auth{Type: "none"})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.UpdateRepositorySyncState(repo.ID, newSHA, newMsg, "", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if _, err := d.CreateProject(&db.Project{
		RepoID:      repo.ID,
		Name:        "split-be",
		Slug:        "split-be",
		ComposePath: "apps/split-be/docker-compose.yml",
		WatchDir:    "apps/split-be",
		AutoSync:    true,
		PullImages:  true,
		SyncStatus:  "failed",
		LastError:   `Conflict. The container name "/split-be" is already in use`,
	}); err != nil {
		t.Fatal(err)
	}

	// Simulate Stello restart after update.sh with a fresh Reconciler.
	r2 := New(dataDir, d, v, nil)
	var mu sync.Mutex
	var events []string
	r2.downFn = func(_ context.Context, slug, _ string) error {
		mu.Lock()
		events = append(events, "down:"+slug)
		mu.Unlock()
		return nil
	}
	r2.deployFn = func(_ context.Context, opts compose.DeployOptions, w io.Writer) error {
		_, _ = fmt.Fprintf(w, "deployed %s\n", opts.Slug)
		mu.Lock()
		events = append(events, "deploy:"+opts.Slug)
		mu.Unlock()
		return nil
	}

	r2.reconcileOnStartup(context.Background())

	waitUntil(t, func() bool {
		projs, err := d.ListProjectsByRepo(repo.ID)
		return err == nil && len(projs) == 1 && projs[0].Slug == "split-be" &&
			projs[0].SyncStatus == "synced" && projs[0].LastDeployedHash != ""
	})

	mu.Lock()
	defer mu.Unlock()
	if len(events) != 2 || events[0] != "down:old-stack" || events[1] != "deploy:split-be" {
		t.Fatalf("expected [down:old-stack deploy:split-be], got %v", events)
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
