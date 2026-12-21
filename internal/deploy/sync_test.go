package deploy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

type memTransport struct {
	mu           sync.Mutex
	files        map[string][]byte
	dirs         map[string]bool
	concurrent   bool
	failUploadOn string
	failRename   bool
	writes       []string
	removes      []string
}

func newMemTransport(concurrent bool) *memTransport {
	return &memTransport{
		files:      make(map[string][]byte),
		dirs:       make(map[string]bool),
		concurrent: concurrent,
	}
}

func (m *memTransport) ReadFile(remotePath string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	b, ok := m.files[remotePath]
	if !ok {
		return nil, os.ErrNotExist
	}
	cp := make([]byte, len(b))
	copy(cp, b)
	return cp, nil
}

func (m *memTransport) WriteFile(remotePath string, data io.Reader, _ int64) error {
	b, err := io.ReadAll(data)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failUploadOn != "" && strings.HasSuffix(remotePath, "/"+m.failUploadOn) {
		return errors.New("simulated upload failure")
	}
	m.files[remotePath] = b
	m.writes = append(m.writes, remotePath)
	return nil
}

func (m *memTransport) Remove(remotePath string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.files, remotePath)
	m.removes = append(m.removes, remotePath)
	return nil
}

func (m *memTransport) MkdirAll(remoteDir string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.dirs[remoteDir] = true
	return nil
}

func (m *memTransport) Rename(oldPath, newPath string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failRename {
		return errors.New("rename over existing rejected")
	}
	b, ok := m.files[oldPath]
	if !ok {
		return os.ErrNotExist
	}
	m.files[newPath] = b
	delete(m.files, oldPath)
	return nil
}

func (m *memTransport) SupportsConcurrency() bool { return m.concurrent }
func (m *memTransport) Close() error              { return nil }

func writeLocalFile(t *testing.T, root, rel, content string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestScanLocalDotfilesIgnoresAndExcludes(t *testing.T) {
	src := t.TempDir()
	writeLocalFile(t, src, "index.html", "<h1>hi</h1>")
	writeLocalFile(t, src, ".htaccess", "RewriteEngine On")
	writeLocalFile(t, src, ".next/server.js", "console.log('ok')")
	writeLocalFile(t, src, ".git/HEAD", "ref: refs/heads/main")
	writeLocalFile(t, src, ManifestFilename, `{"version":1,"files":{}}`)
	writeLocalFile(t, src, "node_modules/pkg/index.js", "module.exports = {}")
	writeLocalFile(t, src, "public/uploads/avatar.png", "pngdata")
	writeLocalFile(t, src, "public/logo.png", "logo")
	// Add a symlink that should be skipped with a warning.
	if err := os.Symlink(filepath.Join(src, "index.html"), filepath.Join(src, "link.html")); err != nil {
		t.Fatal(err)
	}

	var warnings []string
	m := NewMatcher([]string{"node_modules", "public/uploads"})
	files, err := ScanLocal(src, m, func(msg string) { warnings = append(warnings, msg) })
	if err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{"index.html", ".htaccess", ".next/server.js", "public/logo.png"} {
		if _, ok := files[want]; !ok {
			t.Errorf("expected %q to be included", want)
		}
	}
	for _, skip := range []string{".git/HEAD", ManifestFilename, "node_modules/pkg/index.js", "public/uploads/avatar.png", "link.html"} {
		if _, ok := files[skip]; ok {
			t.Errorf("expected %q to be excluded", skip)
		}
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "link.html") {
		t.Errorf("expected 1 symlink warning for link.html, got %v", warnings)
	}
}

func TestSyncIncrementalDeleteExcludeRestartAndDryRun(t *testing.T) {
	src := t.TempDir()
	dest := "/home/user/app"
	writeLocalFile(t, src, "a.js", "v1")
	writeLocalFile(t, src, "b.js", "v1")
	writeLocalFile(t, src, "node_modules/dep.js", "local-dep")

	tr := newMemTransport(true)
	// Simulate pre-existing untracked remote files & cPanel node_modules symlink target.
	tr.files[dest+"/uploads/user.png"] = []byte("keep-me")
	tr.files[dest+"/node_modules/native.js"] = []byte("keep-symlink")

	var out bytes.Buffer
	// 1. Initial sync with --exclude node_modules --restart
	res, err := Run(context.Background(), tr, Options{
		Src:      src,
		Dest:     dest,
		Excludes: []string{"node_modules"},
		Restart:  true,
		Stdout:   &out,
	})
	if err != nil {
		t.Fatalf("initial sync failed: %v", err)
	}
	if res.Uploaded != 2 || res.Skipped != 0 || res.Deleted != 0 || !res.Restarted {
		t.Fatalf("unexpected initial result: %+v", res)
	}
	if _, ok := tr.files[dest+"/node_modules/dep.js"]; ok {
		t.Fatalf("excluded node_modules file should not have been uploaded")
	}
	if len(tr.files[dest+"/"+RestartRelPath]) == 0 {
		t.Fatalf("expected restart.txt to contain a UTC timestamp")
	}

	// 2. Second sync with no changes skips both files.
	out.Reset()
	res, err = Run(context.Background(), tr, Options{
		Src:      src,
		Dest:     dest,
		Excludes: []string{"node_modules"},
		Stdout:   &out,
	})
	if err != nil {
		t.Fatalf("noop sync failed: %v", err)
	}
	if res.Uploaded != 0 || res.Skipped != 2 {
		t.Fatalf("expected 0 uploaded / 2 skipped, got %+v", res)
	}

	// 3. Remove b.js, update a.js, add c.js. Dry-run must make zero writes/removes.
	_ = os.Remove(filepath.Join(src, "b.js"))
	writeLocalFile(t, src, "a.js", "v2")
	writeLocalFile(t, src, "c.js", "v1")
	tr.writes = nil
	tr.removes = nil
	out.Reset()

	res, err = Run(context.Background(), tr, Options{
		Src:      src,
		Dest:     dest,
		Excludes: []string{"node_modules"},
		Delete:   true,
		Restart:  true,
		DryRun:   true,
		Stdout:   &out,
	})
	if err != nil {
		t.Fatalf("dry-run failed: %v", err)
	}
	if len(tr.writes) != 0 || len(tr.removes) != 0 {
		t.Fatalf("dry-run performed remote mutations: writes=%v removes=%v", tr.writes, tr.removes)
	}
	if res.Uploaded != 2 || res.Deleted != 1 || !res.Restarted {
		t.Fatalf("unexpected dry-run summary: %+v", res)
	}

	// 4. Additive run (no --delete) leaves b.js intact.
	out.Reset()
	res, err = Run(context.Background(), tr, Options{
		Src:      src,
		Dest:     dest,
		Excludes: []string{"node_modules"},
		Stdout:   &out,
	})
	if err != nil {
		t.Fatalf("additive sync failed: %v", err)
	}
	if _, ok := tr.files[dest+"/b.js"]; !ok {
		t.Fatalf("expected b.js to stay on remote without --delete")
	}

	// 5. Real --delete run removes tracked b.js, keeps untracked uploads/user.png and excluded node_modules.
	// Also test rename fallback overwrite on SaveManifest.
	tr.failRename = true
	out.Reset()
	res, err = Run(context.Background(), tr, Options{
		Src:      src,
		Dest:     dest,
		Excludes: []string{"node_modules"},
		Delete:   true,
		Stdout:   &out,
	})
	if err != nil {
		t.Fatalf("delete sync failed: %v", err)
	}
	if res.Deleted != 1 {
		t.Fatalf("expected 1 delete, got %+v", res)
	}
	if _, ok := tr.files[dest+"/b.js"]; ok {
		t.Fatalf("expected tracked b.js to be deleted")
	}
	if _, ok := tr.files[dest+"/uploads/user.png"]; !ok {
		t.Fatalf("expected untracked uploads/user.png to stay untouched")
	}
	if _, ok := tr.files[dest+"/node_modules/native.js"]; !ok {
		t.Fatalf("expected excluded node_modules/native.js to stay untouched")
	}
	if _, ok := tr.files[dest+"/"+ManifestTmpFilename]; ok {
		t.Fatalf("expected temporary manifest to be cleaned up after fallback write")
	}
}

func TestSyncPartialFailurePersistsProgressAndSkipsRestart(t *testing.T) {
	src := t.TempDir()
	dest := "/home/user/app"
	writeLocalFile(t, src, "01.txt", "one")
	writeLocalFile(t, src, "02.txt", "two")
	writeLocalFile(t, src, "03.txt", "three")

	tr := newMemTransport(false) // sequential for deterministic ordering
	tr.failUploadOn = "02.txt"

	_, err := Run(context.Background(), tr, Options{
		Src:     src,
		Dest:    dest,
		Restart: true,
	})
	if err == nil {
		t.Fatalf("expected upload error on 02.txt")
	}
	if _, restarted := tr.files[dest+"/"+RestartRelPath]; restarted {
		t.Fatalf("restart.txt must not be written after a failed deploy")
	}

	raw, err := tr.ReadFile(dest + "/" + ManifestFilename)
	if err != nil {
		t.Fatalf("expected partial manifest to be persisted: %v", err)
	}
	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("invalid persisted manifest: %v", err)
	}
	if _, ok := m.Files["01.txt"]; !ok {
		t.Fatalf("expected 01.txt to be recorded in partial manifest")
	}
	if _, ok := m.Files["02.txt"]; ok {
		t.Fatalf("failed file 02.txt must not be recorded in partial manifest")
	}

	// Retry clears failure and uploads only remaining files (02.txt and 03.txt).
	tr.failUploadOn = ""
	res, err := Run(context.Background(), tr, Options{
		Src:     src,
		Dest:    dest,
		Restart: true,
	})
	if err != nil {
		t.Fatalf("retry sync failed: %v", err)
	}
	if res.Skipped != 1 || res.Uploaded != 2 || !res.Restarted {
		t.Fatalf("expected 1 skipped / 2 uploaded / restarted, got %+v", res)
	}
}

func TestBuildPlanProtectsExcludedTrackedEntry(t *testing.T) {
	remote := newManifest()
	remote.Files["node_modules/old.js"] = "abc"
	remote.Files["gone.js"] = "def"

	plan := BuildPlan(map[string]LocalFile{}, remote, NewMatcher([]string{"node_modules"}), true, false)
	if len(plan.Delete) != 1 || plan.Delete[0] != "gone.js" {
		t.Fatalf("expected only gone.js in delete plan, got %v", plan.Delete)
	}
}

func TestConcurrentUploadsDoNotRace(t *testing.T) {
	src := t.TempDir()
	for i := range 12 {
		writeLocalFile(t, src, filepath.ToSlash(filepath.Join("dir", string(rune('a'+i))+".txt")), "payload")
	}
	tr := newMemTransport(true)
	res, err := Run(context.Background(), tr, Options{Src: src, Dest: "/app"})
	if err != nil {
		t.Fatalf("concurrent sync failed: %v", err)
	}
	if res.Uploaded != 12 {
		t.Fatalf("expected 12 uploaded, got %d", res.Uploaded)
	}
}
