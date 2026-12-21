package deploy

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"strings"
)

const manifestVersion = 1

// Manifest tracks deployed file paths and their SHA-256 digests.
type Manifest struct {
	Version int               `json:"version"`
	Files   map[string]string `json:"files"`
}

func newManifest() Manifest {
	return Manifest{
		Version: manifestVersion,
		Files:   make(map[string]string),
	}
}

func (m Manifest) clone() Manifest {
	out := newManifest()
	if m.Version > 0 {
		out.Version = m.Version
	}
	maps.Copy(out.Files, m.Files)
	return out
}

// LocalFile represents a scanned regular file inside the source directory.
type LocalFile struct {
	RelPath  string
	FullPath string
	Size     int64
	SHA256   string
}

// Matcher tests normalized forward-slash relative paths against built-in ignores
// and user-supplied exclude patterns.
type Matcher struct {
	patterns []string
}

// NewMatcher builds a Matcher from repeatable --exclude patterns.
func NewMatcher(patterns []string) *Matcher {
	cleaned := make([]string, 0, len(patterns))
	for _, raw := range patterns {
		p := strings.TrimSpace(strings.ReplaceAll(raw, "\\", "/"))
		p = strings.TrimPrefix(p, "./")
		p = strings.TrimPrefix(p, "/")
		p = strings.TrimRight(p, "/")
		if p != "" {
			cleaned = append(cleaned, p)
		}
	}
	return &Matcher{patterns: cleaned}
}

// IsExcluded reports whether relPath should be ignored for both upload and delete.
func (m *Matcher) IsExcluded(relPath string) bool {
	rel := normalizeRel(relPath)
	if rel == "" {
		return false
	}

	// Hard-ignored metadata paths.
	if rel == ManifestFilename || rel == ManifestTmpFilename {
		return true
	}
	segments := strings.Split(rel, "/")
	for _, seg := range segments {
		if seg == ".git" {
			return true
		}
	}

	for _, pat := range m.patterns {
		if matchExclude(pat, rel, segments) {
			return true
		}
	}
	return false
}

func matchExclude(pat, rel string, segments []string) bool {
	// Patterns with a slash are anchored to the source/dest root.
	if strings.Contains(pat, "/") {
		if matched, _ := path.Match(pat, rel); matched {
			return true
		}
		// Treat a directory prefix match (e.g. public/uploads) as excluding descendants.
		for i := 1; i <= len(segments); i++ {
			prefix := strings.Join(segments[:i], "/")
			if matched, _ := path.Match(pat, prefix); matched {
				return true
			}
		}
		return false
	}

	// Bare patterns match any segment (e.g. node_modules, *.log) or full basename.
	for _, seg := range segments {
		if matched, _ := path.Match(pat, seg); matched {
			return true
		}
	}
	return false
}

func normalizeRel(rel string) string {
	rel = strings.ReplaceAll(rel, "\\", "/")
	rel = path.Clean(strings.TrimPrefix(rel, "./"))
	rel = strings.TrimPrefix(rel, "/")
	if rel == "." {
		return ""
	}
	return rel
}

// ScanLocal walks src recursively, hashes regular files with SHA-256, includes
// dotfiles by default, skips symlinks (calling warn when non-nil), and skips
// paths matched by matcher.
func ScanLocal(src string, matcher *Matcher, warn func(string)) (map[string]LocalFile, error) {
	info, err := os.Stat(src)
	if err != nil {
		return nil, fmt.Errorf("stat source %q: %w", src, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("source %q is not a directory", src)
	}

	files := make(map[string]LocalFile)
	err = filepath.WalkDir(src, func(fullPath string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		relOS, err := filepath.Rel(src, fullPath)
		if err != nil {
			return err
		}
		if relOS == "." {
			return nil
		}
		rel := normalizeRel(filepath.ToSlash(relOS))

		if d.IsDir() {
			if matcher != nil && matcher.IsExcluded(rel) {
				return filepath.SkipDir
			}
			return nil
		}
		if matcher != nil && matcher.IsExcluded(rel) {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			if warn != nil {
				warn(fmt.Sprintf("skipping symlink %s", rel))
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}

		sum, size, err := hashFileSHA256(fullPath)
		if err != nil {
			return fmt.Errorf("hash %s: %w", rel, err)
		}
		files[rel] = LocalFile{
			RelPath:  rel,
			FullPath: fullPath,
			Size:     size,
			SHA256:   sum,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return files, nil
}

func hashFileSHA256(filePath string) (string, int64, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()

	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}
