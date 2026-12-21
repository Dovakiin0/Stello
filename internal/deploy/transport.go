package deploy

import (
	"fmt"
	"io"
	"path"
	"strconv"
	"strings"
)

// Protocol selects the remote transfer protocol.
type Protocol string

const (
	ProtocolSFTP Protocol = "sftp"
	ProtocolFTPS Protocol = "ftps"
	ProtocolFTP  Protocol = "ftp"

	ManifestFilename    = ".htstello-sync.json"
	ManifestTmpFilename = ".htstello-sync.json.tmp"
	RestartRelPath      = "tmp/restart.txt"
)

// Transport abstracts remote file operations for SFTP, FTPS/FTP, and tests.
type Transport interface {
	ReadFile(remotePath string) ([]byte, error) // returns os.ErrNotExist when absent
	WriteFile(remotePath string, data io.Reader, size int64) error
	Remove(remotePath string) error // ignores missing files
	MkdirAll(remoteDir string) error
	Rename(oldPath, newPath string) error
	SupportsConcurrency() bool
	Close() error
}

// Config holds connection and authentication settings for a remote host.
type Config struct {
	Protocol Protocol
	Host     string
	Port     int
	User     string
	Password string
	SSHKey   string // inline PEM text or path to a private key file
	HostKey  string // optional SSH known_hosts line or "<alg> <key>"
}

// Options controls a single sync invocation.
type Options struct {
	Src      string
	Dest     string
	Excludes []string
	Delete   bool
	Restart  bool
	DryRun   bool
	Stdout   io.Writer
	Stderr   io.Writer
}

// ParseProtocol validates and normalizes a protocol name.
func ParseProtocol(raw string) (Protocol, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", string(ProtocolSFTP):
		return ProtocolSFTP, nil
	case string(ProtocolFTPS):
		return ProtocolFTPS, nil
	case string(ProtocolFTP):
		return ProtocolFTP, nil
	default:
		return "", fmt.Errorf("unsupported protocol %q (allowed: sftp, ftps, ftp)", raw)
	}
}

// DefaultPort returns the standard port for p.
func DefaultPort(p Protocol) int {
	switch p {
	case ProtocolFTPS, ProtocolFTP:
		return 21
	default:
		return 22
	}
}

// ParsePort parses an optional port string, returning fallback when empty.
func ParsePort(raw string, fallback int) (int, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return fallback, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || n > 65535 {
		return 0, fmt.Errorf("invalid port %q (must be 1..65535)", raw)
	}
	return n, nil
}

// NormalizeAndValidate fills default protocol/port and checks required fields.
func (c *Config) NormalizeAndValidate() error {
	p, err := ParseProtocol(string(c.Protocol))
	if err != nil {
		return err
	}
	c.Protocol = p
	c.Host = strings.TrimSpace(c.Host)
	c.User = strings.TrimSpace(c.User)
	if c.Host == "" {
		return fmt.Errorf("STELLO_HOST is required")
	}
	if c.User == "" {
		return fmt.Errorf("STELLO_USER is required")
	}
	if c.Port == 0 {
		c.Port = DefaultPort(c.Protocol)
	}
	if c.Port < 1 || c.Port > 65535 {
		return fmt.Errorf("invalid port %d (must be 1..65535)", c.Port)
	}
	if c.Protocol == ProtocolSFTP {
		if strings.TrimSpace(c.SSHKey) == "" && c.Password == "" {
			return fmt.Errorf("SFTP requires STELLO_SSH_KEY or STELLO_PASSWORD")
		}
	} else {
		if c.Password == "" {
			return fmt.Errorf("%s requires STELLO_PASSWORD", strings.ToUpper(string(c.Protocol)))
		}
	}
	return nil
}

// JoinRemote joins a remote destination root with a forward-slash relative path.
func JoinRemote(dest, rel string) string {
	dest = strings.ReplaceAll(strings.TrimSpace(dest), "\\", "/")
	rel = strings.TrimPrefix(strings.ReplaceAll(rel, "\\", "/"), "/")
	if dest == "" || dest == "." {
		return path.Clean(rel)
	}
	if rel == "" {
		return path.Clean(dest)
	}
	return path.Clean(dest + "/" + rel)
}
