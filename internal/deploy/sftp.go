package deploy

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

const dialTimeout = 20 * time.Second

type sftpTransport struct {
	sshClient  *ssh.Client
	sftpClient *sftp.Client
}

// DialSFTP opens an authenticated SSH+SFTP session using cfg.
func DialSFTP(cfg Config, stderr io.Writer) (Transport, error) {
	sshCfg, err := buildSSHClientConfig(cfg, stderr)
	if err != nil {
		return nil, err
	}
	addr := net.JoinHostPort(cfg.Host, fmt.Sprintf("%d", cfg.Port))
	sshClient, err := ssh.Dial("tcp", addr, sshCfg)
	if err != nil {
		return nil, fmt.Errorf("SSH dial %s: %w", addr, err)
	}
	sftpClient, err := sftp.NewClient(sshClient)
	if err != nil {
		_ = sshClient.Close()
		return nil, fmt.Errorf("SFTP session %s: %w", addr, err)
	}
	return &sftpTransport{
		sshClient:  sshClient,
		sftpClient: sftpClient,
	}, nil
}

func buildSSHClientConfig(cfg Config, stderr io.Writer) (*ssh.ClientConfig, error) {
	var authMethods []ssh.AuthMethod
	if strings.TrimSpace(cfg.SSHKey) != "" {
		signer, err := parseSSHSigner(cfg.SSHKey, cfg.Password)
		if err != nil {
			return nil, err
		}
		authMethods = append(authMethods, ssh.PublicKeys(signer))
	}
	if cfg.Password != "" {
		authMethods = append(authMethods, ssh.Password(cfg.Password))
	}
	if len(authMethods) == 0 {
		return nil, fmt.Errorf("SFTP requires STELLO_SSH_KEY or STELLO_PASSWORD")
	}

	hostKeyCB, err := buildHostKeyCallback(cfg.HostKey, stderr)
	if err != nil {
		return nil, err
	}

	return &ssh.ClientConfig{
		User:            cfg.User,
		Auth:            authMethods,
		HostKeyCallback: hostKeyCB,
		Timeout:         dialTimeout,
	}, nil
}

func parseSSHSigner(raw, passphrase string) (ssh.Signer, error) {
	trimmed := strings.TrimSpace(raw)
	var keyBytes []byte
	if strings.Contains(trimmed, "-----BEGIN") {
		keyBytes = []byte(trimmed + "\n")
	} else {
		b, err := os.ReadFile(trimmed)
		if err != nil {
			return nil, fmt.Errorf("read SSH key file %q: %w", trimmed, err)
		}
		keyBytes = b
	}

	signer, err := ssh.ParsePrivateKey(keyBytes)
	if err != nil {
		var passErr *ssh.PassphraseMissingError
		if errors.As(err, &passErr) && passphrase != "" {
			signer, err = ssh.ParsePrivateKeyWithPassphrase(keyBytes, []byte(passphrase))
		}
		if err != nil {
			return nil, fmt.Errorf("parse SSH private key: %w", err)
		}
	}
	return signer, nil
}

func buildHostKeyCallback(raw string, stderr io.Writer) (ssh.HostKeyCallback, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		if stderr != nil {
			fmt.Fprintln(stderr, "note: STELLO_HOST_KEY not set; skipping SSH host key verification")
		}
		return ssh.InsecureIgnoreHostKey(), nil
	}

	// Support either known_hosts ("host alg base64...") or authorized_key ("alg base64...") lines.
	for _, line := range strings.Split(trimmed, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if pub, _, _, _, err := ssh.ParseAuthorizedKey([]byte(line)); err == nil {
			return ssh.FixedHostKey(pub), nil
		}
		fields := strings.Fields(line)
		if len(fields) >= 3 {
			candidate := strings.Join(fields[1:], " ")
			if pub, _, _, _, err := ssh.ParseAuthorizedKey([]byte(candidate)); err == nil {
				return ssh.FixedHostKey(pub), nil
			}
		}
		return nil, fmt.Errorf("invalid STELLO_HOST_KEY line: %q", line)
	}
	return nil, fmt.Errorf("STELLO_HOST_KEY contains no usable public key")
}

func (s *sftpTransport) ReadFile(remotePath string) ([]byte, error) {
	f, err := s.sftpClient.Open(remotePath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, os.ErrNotExist
		}
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(f)
}

func (s *sftpTransport) WriteFile(remotePath string, data io.Reader, _ int64) error {
	f, err := s.sftpClient.OpenFile(remotePath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, data); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

func (s *sftpTransport) Remove(remotePath string) error {
	err := s.sftpClient.Remove(remotePath)
	if err != nil && errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func (s *sftpTransport) MkdirAll(remoteDir string) error {
	return s.sftpClient.MkdirAll(remoteDir)
}

func (s *sftpTransport) Rename(oldPath, newPath string) error {
	return s.sftpClient.PosixRename(oldPath, newPath)
}

func (s *sftpTransport) SupportsConcurrency() bool {
	return true
}

func (s *sftpTransport) Close() error {
	err1 := s.sftpClient.Close()
	err2 := s.sshClient.Close()
	return errors.Join(err1, err2)
}
