package deploy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"slices"
	"sync"
	"time"
)

const sftpConcurrency = 4

// Plan describes the diff between local files and the remote manifest.
type Plan struct {
	Upload  []LocalFile
	Skip    []string
	Delete  []string
	Restart bool
}

// Result summarizes what a sync run performed (or would perform in dry-run mode).
type Result struct {
	Uploaded  int
	Skipped   int
	Deleted   int
	Restarted bool
	DryRun    bool
}

// BuildPlan computes uploads, skips, and manifest-scoped deletes.
func BuildPlan(local map[string]LocalFile, remote Manifest, matcher *Matcher, allowDelete, restart bool) Plan {
	var plan Plan
	plan.Restart = restart

	localPaths := make([]string, 0, len(local))
	for rel := range local {
		localPaths = append(localPaths, rel)
	}
	slices.Sort(localPaths)

	for _, rel := range localPaths {
		lf := local[rel]
		if prevHash, ok := remote.Files[rel]; ok && prevHash == lf.SHA256 {
			plan.Skip = append(plan.Skip, rel)
		} else {
			plan.Upload = append(plan.Upload, lf)
		}
	}

	if allowDelete {
		remotePaths := make([]string, 0, len(remote.Files))
		for rel := range remote.Files {
			remotePaths = append(remotePaths, rel)
		}
		slices.Sort(remotePaths)

		for _, rel := range remotePaths {
			if _, exists := local[rel]; exists {
				continue
			}
			if matcher != nil && matcher.IsExcluded(rel) {
				continue
			}
			plan.Delete = append(plan.Delete, rel)
		}
	}

	return plan
}

// LoadManifest fetches <dest>/.htstello-sync.json, returning an empty manifest if missing.
func LoadManifest(tr Transport, dest string) (Manifest, bool, error) {
	remotePath := JoinRemote(dest, ManifestFilename)
	data, err := tr.ReadFile(remotePath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return newManifest(), false, nil
		}
		return Manifest{}, false, fmt.Errorf("read remote manifest %s: %w", remotePath, err)
	}
	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return Manifest{}, true, fmt.Errorf("parse remote manifest %s: %w", remotePath, err)
	}
	if m.Files == nil {
		m.Files = make(map[string]string)
	}
	if m.Version == 0 {
		m.Version = manifestVersion
	}
	return m, true, nil
}

// SaveManifest writes <dest>/.htstello-sync.json via temp file + rename, falling
// back to direct overwrite when a server rejects renaming over an existing file.
func SaveManifest(tr Transport, dest string, m Manifest) error {
	m.Version = manifestVersion
	if m.Files == nil {
		m.Files = make(map[string]string)
	}
	payload, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal manifest: %w", err)
	}
	payload = append(payload, '\n')

	destDir := JoinRemote(dest, "")
	if destDir != "" && destDir != "." {
		if err := tr.MkdirAll(destDir); err != nil {
			return fmt.Errorf("create destination directory %s: %w", destDir, err)
		}
	}

	tmpPath := JoinRemote(dest, ManifestTmpFilename)
	finalPath := JoinRemote(dest, ManifestFilename)
	if err := tr.WriteFile(tmpPath, bytes.NewReader(payload), int64(len(payload))); err != nil {
		return fmt.Errorf("write temporary manifest %s: %w", tmpPath, err)
	}
	if err := tr.Rename(tmpPath, finalPath); err != nil {
		// Some FTP servers reject renaming over an existing file.
		if werr := tr.WriteFile(finalPath, bytes.NewReader(payload), int64(len(payload))); werr != nil {
			_ = tr.Remove(tmpPath)
			return fmt.Errorf("save manifest %s (rename: %v; direct write: %w)", finalPath, err, werr)
		}
		_ = tr.Remove(tmpPath)
	}
	return nil
}

// Run executes the full scan -> manifest load -> plan -> upload/delete -> save -> restart flow.
func Run(ctx context.Context, tr Transport, opts Options) (Result, error) {
	stdout := opts.Stdout
	if stdout == nil {
		stdout = io.Discard
	}
	stderr := opts.Stderr
	if stderr == nil {
		stderr = io.Discard
	}

	matcher := NewMatcher(opts.Excludes)
	localFiles, err := ScanLocal(opts.Src, matcher, func(msg string) {
		fmt.Fprintf(stderr, "warning: %s\n", msg)
	})
	if err != nil {
		return Result{}, err
	}

	remoteManifest, exists, err := LoadManifest(tr, opts.Dest)
	if err != nil {
		return Result{}, err
	}
	if !exists {
		fmt.Fprintf(stdout, "No remote manifest found; performing initial sync.\n")
	}

	plan := BuildPlan(localFiles, remoteManifest, matcher, opts.Delete, opts.Restart)
	res := Result{
		Skipped: len(plan.Skip),
		DryRun:  opts.DryRun,
	}

	if opts.DryRun {
		printDryRun(stdout, plan)
		res.Uploaded = len(plan.Upload)
		res.Deleted = len(plan.Delete)
		res.Restarted = plan.Restart
		return res, nil
	}

	if len(plan.Upload) == 0 && len(plan.Delete) == 0 {
		fmt.Fprintf(stdout, "Nothing changed (%d skipped).\n", res.Skipped)
		if !exists {
			if err := SaveManifest(tr, opts.Dest, remoteManifest); err != nil {
				return res, err
			}
		}
		if opts.Restart {
			if err := triggerRestart(tr, opts.Dest); err != nil {
				return res, err
			}
			res.Restarted = true
			fmt.Fprintf(stdout, "Updated %s\n", JoinRemote(opts.Dest, RestartRelPath))
		}
		return res, nil
	}

	nextManifest := remoteManifest.clone()
	var (
		mu          sync.Mutex
		dirCache    = make(map[string]bool)
		dirMu       sync.Mutex
		dirty       bool
		uploadedCnt int
		deletedCnt  int
	)

	ensureDir := func(dir string) error {
		if dir == "" || dir == "." {
			return nil
		}
		dirMu.Lock()
		defer dirMu.Unlock()
		if dirCache[dir] {
			return nil
		}
		if err := tr.MkdirAll(dir); err != nil {
			return err
		}
		dirCache[dir] = true
		return nil
	}

	uploadOne := func(lf LocalFile) error {
		remotePath := JoinRemote(opts.Dest, lf.RelPath)
		remoteDir := path.Dir(remotePath)
		if err := ensureDir(remoteDir); err != nil {
			return fmt.Errorf("mkdir %s: %w", remoteDir, err)
		}
		f, err := os.Open(lf.FullPath)
		if err != nil {
			return fmt.Errorf("open %s: %w", lf.RelPath, err)
		}
		defer f.Close()

		if err := tr.WriteFile(remotePath, f, lf.Size); err != nil {
			return fmt.Errorf("upload %s: %w", lf.RelPath, err)
		}

		mu.Lock()
		nextManifest.Files[lf.RelPath] = lf.SHA256
		dirty = true
		uploadedCnt++
		fmt.Fprintf(stdout, "  upload %s\n", lf.RelPath)
		mu.Unlock()
		return nil
	}

	uploadErr := runUploads(ctx, plan.Upload, tr.SupportsConcurrency(), uploadOne)
	mu.Lock()
	res.Uploaded = uploadedCnt
	shouldFlush := dirty
	mu.Unlock()

	if uploadErr != nil {
		if shouldFlush {
			if serr := SaveManifest(tr, opts.Dest, nextManifest); serr != nil {
				fmt.Fprintf(stderr, "warning: failed to persist partial manifest: %v\n", serr)
			}
		}
		return res, uploadErr
	}

	for _, rel := range plan.Delete {
		if err := ctx.Err(); err != nil {
			if shouldFlush {
				if serr := SaveManifest(tr, opts.Dest, nextManifest); serr != nil {
					fmt.Fprintf(stderr, "warning: failed to persist partial manifest: %v\n", serr)
				}
			}
			return res, err
		}
		remotePath := JoinRemote(opts.Dest, rel)
		if err := tr.Remove(remotePath); err != nil {
			if shouldFlush {
				if serr := SaveManifest(tr, opts.Dest, nextManifest); serr != nil {
					fmt.Fprintf(stderr, "warning: failed to persist partial manifest: %v\n", serr)
				}
			}
			return res, fmt.Errorf("delete %s: %w", rel, err)
		}
		delete(nextManifest.Files, rel)
		dirty = true
		shouldFlush = true
		deletedCnt++
		fmt.Fprintf(stdout, "  delete %s\n", rel)
	}
	res.Deleted = deletedCnt

	if err := SaveManifest(tr, opts.Dest, nextManifest); err != nil {
		return res, err
	}

	if opts.Restart {
		if err := triggerRestart(tr, opts.Dest); err != nil {
			return res, err
		}
		res.Restarted = true
		fmt.Fprintf(stdout, "Updated %s\n", JoinRemote(opts.Dest, RestartRelPath))
	}

	fmt.Fprintf(stdout, "Done: %d uploaded, %d skipped, %d deleted.\n", res.Uploaded, res.Skipped, res.Deleted)
	return res, nil
}

func runUploads(ctx context.Context, files []LocalFile, concurrent bool, fn func(LocalFile) error) error {
	if len(files) == 0 {
		return nil
	}
	workers := 1
	if concurrent && len(files) > 1 {
		workers = min(sftpConcurrency, len(files))
	}
	if workers == 1 {
		for _, lf := range files {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := fn(lf); err != nil {
				return err
			}
		}
		return nil
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	jobs := make(chan LocalFile)
	var (
		wg       sync.WaitGroup
		errOnce  sync.Once
		firstErr error
	)
	recordErr := func(err error) {
		errOnce.Do(func() {
			firstErr = err
			cancel()
		})
	}

	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for lf := range jobs {
				if ctx.Err() != nil {
					return
				}
				if err := fn(lf); err != nil {
					recordErr(err)
					return
				}
			}
		}()
	}

dispatch:
	for _, lf := range files {
		select {
		case <-ctx.Done():
			break dispatch
		case jobs <- lf:
		}
	}
	close(jobs)
	wg.Wait()
	return firstErr
}

func triggerRestart(tr Transport, dest string) error {
	tmpDir := JoinRemote(dest, "tmp")
	if err := tr.MkdirAll(tmpDir); err != nil {
		return fmt.Errorf("create restart directory %s: %w", tmpDir, err)
	}
	payload := []byte(time.Now().UTC().Format(time.RFC3339Nano) + "\n")
	restartPath := JoinRemote(dest, RestartRelPath)
	if err := tr.WriteFile(restartPath, bytes.NewReader(payload), int64(len(payload))); err != nil {
		return fmt.Errorf("write restart file %s: %w", restartPath, err)
	}
	return nil
}

func printDryRun(w io.Writer, plan Plan) {
	fmt.Fprintf(w, "Dry run (no remote changes):\n")
	for _, lf := range plan.Upload {
		fmt.Fprintf(w, "  [upload] %s (%d bytes)\n", lf.RelPath, lf.Size)
	}
	for _, rel := range plan.Delete {
		fmt.Fprintf(w, "  [delete] %s\n", rel)
	}
	if plan.Restart {
		fmt.Fprintf(w, "  [restart] %s\n", RestartRelPath)
	}
	fmt.Fprintf(w, "Plan: %d upload, %d skip, %d delete", len(plan.Upload), len(plan.Skip), len(plan.Delete))
	if plan.Restart {
		fmt.Fprintf(w, ", restart")
	}
	fmt.Fprintln(w, ".")
}
