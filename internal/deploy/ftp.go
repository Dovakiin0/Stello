package deploy

import (
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/textproto"
	"os"
	"strings"

	"github.com/jlaffaye/ftp"
)

type ftpTransport struct {
	conn *ftp.ServerConn
}

// DialFTP opens an authenticated FTPS (explicit TLS) or plain FTP session.
func DialFTP(cfg Config) (Transport, error) {
	addr := net.JoinHostPort(cfg.Host, fmt.Sprintf("%d", cfg.Port))
	opts := buildFTPDialOptions(cfg)
	conn, err := ftp.Dial(addr, opts...)
	if err != nil {
		return nil, fmt.Errorf("%s dial %s: %w", strings.ToUpper(string(cfg.Protocol)), addr, err)
	}
	if err := conn.Login(cfg.User, cfg.Password); err != nil {
		_ = conn.Quit()
		return nil, fmt.Errorf("%s login %s: %w", strings.ToUpper(string(cfg.Protocol)), addr, err)
	}
	return &ftpTransport{conn: conn}, nil
}

func buildFTPDialOptions(cfg Config) []ftp.DialOption {
	opts := []ftp.DialOption{
		ftp.DialWithTimeout(dialTimeout),
	}
	if cfg.Protocol == ProtocolFTPS {
		opts = append(opts, ftp.DialWithExplicitTLS(&tls.Config{
			ServerName: cfg.Host,
			MinVersion: tls.VersionTLS12,
		}))
	}
	return opts
}

func (f *ftpTransport) ReadFile(remotePath string) ([]byte, error) {
	resp, err := f.conn.Retr(remotePath)
	if err != nil {
		if isFTPNotFound(err) {
			return nil, os.ErrNotExist
		}
		return nil, err
	}
	defer resp.Close()
	return io.ReadAll(resp)
}

func (f *ftpTransport) WriteFile(remotePath string, data io.Reader, _ int64) error {
	return f.conn.Stor(remotePath, data)
}

func (f *ftpTransport) Remove(remotePath string) error {
	err := f.conn.Delete(remotePath)
	if err != nil && isFTPNotFound(err) {
		return nil
	}
	return err
}

func (f *ftpTransport) MkdirAll(remoteDir string) error {
	parts := ftpDirSteps(remoteDir)
	for _, dir := range parts {
		if err := f.conn.MakeDir(dir); err != nil {
			// Ignore "already exists" (550/521); verify if needed only via next step.
			if isFTPAlreadyExists(err) {
				continue
			}
			// Some servers return 550 for existing directories with custom text.
			if curErr := checkFTPDirExists(f.conn, dir); curErr == nil {
				continue
			}
			return fmt.Errorf("mkdir %s: %w", dir, err)
		}
	}
	return nil
}

func (f *ftpTransport) Rename(oldPath, newPath string) error {
	return f.conn.Rename(oldPath, newPath)
}

func (f *ftpTransport) SupportsConcurrency() bool {
	return false
}

func (f *ftpTransport) Close() error {
	return f.conn.Quit()
}

func ftpDirSteps(remoteDir string) []string {
	clean := strings.TrimSpace(strings.ReplaceAll(remoteDir, "\\", "/"))
	if clean == "" || clean == "." || clean == "/" {
		return nil
	}
	isAbs := strings.HasPrefix(clean, "/")
	rawParts := strings.Split(strings.Trim(clean, "/"), "/")
	steps := make([]string, 0, len(rawParts))
	var acc strings.Builder
	if isAbs {
		acc.WriteByte('/')
	}
	for i, seg := range rawParts {
		if seg == "" || seg == "." {
			continue
		}
		if i > 0 && acc.Len() > 0 && !strings.HasSuffix(acc.String(), "/") {
			acc.WriteByte('/')
		}
		acc.WriteString(seg)
		steps = append(steps, acc.String())
	}
	return steps
}

func checkFTPDirExists(conn *ftp.ServerConn, dir string) error {
	orig, err := conn.CurrentDir()
	if err != nil {
		return err
	}
	if err := conn.ChangeDir(dir); err != nil {
		return err
	}
	_ = conn.ChangeDir(orig)
	return nil
}

func isFTPNotFound(err error) bool {
	var protoErr *textproto.Error
	if errors.As(err, &protoErr) && protoErr.Code == ftp.StatusFileUnavailable {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "no such file") || strings.Contains(msg, "not found") || strings.Contains(msg, "can't open")
}

func isFTPAlreadyExists(err error) bool {
	var protoErr *textproto.Error
	if errors.As(err, &protoErr) && (protoErr.Code == 521 || protoErr.Code == 550) {
		msg := strings.ToLower(protoErr.Msg)
		return strings.Contains(msg, "exist")
	}
	return strings.Contains(strings.ToLower(err.Error()), "exist")
}

// Dial connects to the remote host using the protocol configured in cfg.
func Dial(cfg Config, stderr io.Writer) (Transport, error) {
	if err := cfg.NormalizeAndValidate(); err != nil {
		return nil, err
	}
	switch cfg.Protocol {
	case ProtocolSFTP:
		return DialSFTP(cfg, stderr)
	case ProtocolFTPS, ProtocolFTP:
		return DialFTP(cfg)
	default:
		return nil, fmt.Errorf("unsupported protocol %q", cfg.Protocol)
	}
}
