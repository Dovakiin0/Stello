package git

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

var urlCredsRe = regexp.MustCompile(`(?i)(https?://)([^/\s@]+)@`)

type Auth struct {
	Type   string // none | token | ssh
	Secret string // PAT or private key
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'"'"'`) + "'"
}

func sanitizedGitEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		k, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		if strings.HasPrefix(k, "STELLO_") || strings.HasPrefix(k, "GIT_") {
			continue
		}
		env = append(env, kv)
	}
	return append(env, "GIT_TERMINAL_PROMPT=0", "GIT_CONFIG_NOSYSTEM=1")
}

func scrubGitOutput(s string) string {
	return urlCredsRe.ReplaceAllString(s, "${1}***@")
}

func runGit(ctx context.Context, dir, repoURL string, auth Auth, args ...string) (string, error) {
	fullArgs := append([]string{
		"-c", "core.hooksPath=/dev/null",
		"-c", "core.fsmonitor=false",
		"-c", "core.symlinks=false",
		"-c", "protocol.ext.allow=never",
	}, args...)
	cmd := exec.CommandContext(ctx, "git", fullArgs...)
	if dir != "" {
		cmd.Dir = dir
	}

	env := sanitizedGitEnv()
	var cleanup func()

	switch auth.Type {
	case "token":
		if auth.Secret != "" {
			cred := auth.Secret
			if !strings.Contains(cred, ":") {
				if strings.Contains(strings.ToLower(repoURL), "gitlab") {
					cred = "oauth2:" + cred
				} else {
					cred = "x-access-token:" + cred
				}
			}
			encoded := base64.StdEncoding.EncodeToString([]byte(cred))
			env = append(env,
				"GIT_CONFIG_COUNT=1",
				"GIT_CONFIG_KEY_0=http.extraHeader",
				"GIT_CONFIG_VALUE_0=Authorization: Basic "+encoded,
			)
		}
	case "ssh":
		if auth.Secret != "" {
			f, err := os.CreateTemp("", "stello-ssh-*")
			if err != nil {
				return "", err
			}
			keyPath := f.Name()
			if err := f.Chmod(0o600); err != nil {
				_ = f.Close()
				_ = os.Remove(keyPath)
				return "", err
			}
			keyBody := strings.TrimRight(auth.Secret, "\r\n") + "\n"
			if _, err := f.WriteString(keyBody); err != nil {
				_ = f.Close()
				_ = os.Remove(keyPath)
				return "", err
			}
			_ = f.Close()
			cleanup = func() { _ = os.Remove(keyPath) }
			env = append(env, fmt.Sprintf(
				"GIT_SSH_COMMAND=ssh -i %s -o IdentitiesOnly=yes -o StrictHostKeyChecking=accept-new -o BatchMode=yes",
				shellQuote(keyPath),
			))
		}
	}
	if cleanup != nil {
		defer cleanup()
	}

	cmd.Env = env
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		msg := scrubGitOutput(strings.TrimSpace(out.String()))
		if msg == "" {
			msg = scrubGitOutput(err.Error())
		}
		subcmd := "cmd"
		if len(args) > 0 {
			subcmd = args[0]
		}
		return "", fmt.Errorf("git %s: %s", subcmd, msg)
	}
	return strings.TrimSpace(out.String()), nil
}

func validateGitArg(label, val string) error {
	trimmed := strings.TrimSpace(val)
	if trimmed == "" {
		return fmt.Errorf("%s is required", label)
	}
	if strings.HasPrefix(trimmed, "-") {
		return fmt.Errorf("invalid %s: must not start with '-'", label)
	}
	for _, r := range trimmed {
		if r < 0x20 || r == 0x7f {
			return fmt.Errorf("invalid %s: contains control characters", label)
		}
	}
	if label == "url" {
		if idx := strings.Index(trimmed, "::"); idx >= 0 {
			slash := strings.IndexByte(trimmed, '/')
			if slash == -1 || idx < slash {
				return fmt.Errorf("invalid url: remote helper transports are not allowed")
			}
		}
	}
	return nil
}

// LSRemote returns the current commit SHA of refs/heads/<branch>.
func LSRemote(ctx context.Context, url, branch string, auth Auth) (string, error) {
	if err := validateGitArg("url", url); err != nil {
		return "", err
	}
	if err := validateGitArg("branch", branch); err != nil {
		return "", err
	}
	ref := "refs/heads/" + branch
	out, err := runGit(ctx, "", url, auth, "ls-remote", "--", url, ref)
	if err != nil {
		return "", err
	}
	fields := strings.Fields(out)
	if len(fields) == 0 {
		return "", fmt.Errorf("branch %q not found on remote", branch)
	}
	return fields[0], nil
}

// SyncRepo clones or fast-forwards destDir to origin/<branch>, returning HEAD sha and subject.
func SyncRepo(ctx context.Context, destDir, url, branch string, auth Auth) (sha, msg string, err error) {
	if err := validateGitArg("url", url); err != nil {
		return "", "", err
	}
	if err := validateGitArg("branch", branch); err != nil {
		return "", "", err
	}
	gitDir := filepath.Join(destDir, ".git")
	if _, statErr := os.Stat(gitDir); errors.Is(statErr, os.ErrNotExist) {
		if err := os.MkdirAll(filepath.Dir(destDir), 0o755); err != nil {
			return "", "", err
		}
		_ = os.RemoveAll(destDir)
		if _, err := runGit(ctx, "", url, auth, "clone", "--depth=1", "--single-branch", "--branch", branch, "--", url, destDir); err != nil {
			return "", "", err
		}
	} else {
		if _, err := runGit(ctx, destDir, url, auth, "remote", "set-url", "origin", "--", url); err != nil {
			return "", "", err
		}
		if _, err := runGit(ctx, destDir, url, auth, "fetch", "--depth=1", "origin", "--", branch); err != nil {
			return "", "", err
		}
		if _, err := runGit(ctx, destDir, url, auth, "reset", "--hard", "FETCH_HEAD"); err != nil {
			return "", "", err
		}
		if _, err := runGit(ctx, destDir, url, auth, "clean", "-fd"); err != nil {
			return "", "", err
		}
	}

	sha, err = runGit(ctx, destDir, url, auth, "rev-parse", "HEAD")
	if err != nil {
		return "", "", err
	}
	msg, err = runGit(ctx, destDir, url, auth, "log", "-1", "--pretty=%s")
	if err != nil {
		return sha, "", nil
	}
	return sha, msg, nil
}

// SafePath resolves relPath inside repoDir and rejects traversal (including symlinks) outside repoDir.
func SafePath(repoDir, relPath string) (string, error) {
	base, err := filepath.Abs(repoDir)
	if err != nil {
		return "", err
	}
	cleaned := filepath.Clean(strings.TrimSpace(relPath))
	if filepath.IsAbs(cleaned) || strings.HasPrefix(cleaned, "..") {
		return "", fmt.Errorf("invalid path %q: must stay inside repository", relPath)
	}
	joined := filepath.Join(base, cleaned)
	rel, err := filepath.Rel(base, joined)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path escapes repository: %q", relPath)
	}
	if _, lerr := os.Lstat(joined); lerr == nil {
		realBase, err1 := filepath.EvalSymlinks(base)
		realJoined, err2 := filepath.EvalSymlinks(joined)
		if err1 != nil || err2 != nil {
			return "", fmt.Errorf("resolve path %q: %v", relPath, errors.Join(err1, err2))
		}
		realRel, rerr := filepath.Rel(realBase, realJoined)
		if rerr != nil || realRel == ".." || strings.HasPrefix(realRel, ".."+string(filepath.Separator)) {
			return "", fmt.Errorf("symlink escapes repository: %q", relPath)
		}
	}
	return joined, nil
}

// ListComposeFiles discovers Compose YAML files in repoDir (relative slash paths).
func ListComposeFiles(repoDir string) ([]string, error) {
	repoAbs, err := filepath.Abs(repoDir)
	if err != nil {
		return nil, err
	}
	var files []string
	err = filepath.WalkDir(repoAbs, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		lower := strings.ToLower(d.Name())
		if strings.Contains(lower, "compose") && (strings.HasSuffix(lower, ".yml") || strings.HasSuffix(lower, ".yaml")) {
			rel, err := filepath.Rel(repoAbs, path)
			if err != nil {
				return err
			}
			files = append(files, filepath.ToSlash(rel))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(files)
	return files, nil
}

// HashProjectFiles returns a deterministic SHA-256 of either the compose file alone
// (when watchDir is empty or ".") or every non-git file inside watchDir (plus composePath).
func HashProjectFiles(repoDir, composePath, watchDir string) (string, error) {
	repoAbs, err := filepath.Abs(repoDir)
	if err != nil {
		return "", err
	}
	composeAbs, err := SafePath(repoAbs, composePath)
	if err != nil {
		return "", err
	}

	h := sha256.New()
	writeFileHash := func(relLabel, absPath string) error {
		f, err := os.Open(absPath)
		if err != nil {
			return err
		}
		defer f.Close()
		_, _ = fmt.Fprintf(h, "F:%s\n", relLabel)
		if _, err := io.Copy(h, f); err != nil {
			return err
		}
		_, _ = h.Write([]byte("\n"))
		return nil
	}

	watchTrim := strings.TrimSpace(watchDir)
	if watchTrim == "" || watchTrim == "." {
		if err := writeFileHash(filepath.ToSlash(composePath), composeAbs); err != nil {
			return "", err
		}
		return hex.EncodeToString(h.Sum(nil)), nil
	}

	watchAbs, err := SafePath(repoAbs, watchTrim)
	if err != nil {
		return "", err
	}
	var relPaths []string
	err = filepath.WalkDir(watchAbs, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(repoAbs, path)
		if err != nil {
			return err
		}
		relPaths = append(relPaths, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		return "", err
	}

	// Ensure composePath is included even if outside watchDir.
	composeSlash := filepath.ToSlash(filepath.Clean(composePath))
	foundCompose := false
	for _, rp := range relPaths {
		if rp == composeSlash {
			foundCompose = true
			break
		}
	}
	if !foundCompose {
		relPaths = append(relPaths, composeSlash)
	}
	sort.Strings(relPaths)

	for _, rp := range relPaths {
		abs, err := SafePath(repoAbs, rp)
		if err != nil {
			return "", err
		}
		if err := writeFileHash(rp, abs); err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
