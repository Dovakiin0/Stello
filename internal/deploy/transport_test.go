package deploy

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

func TestConfigNormalizeAndValidate(t *testing.T) {
	// Default protocol sftp -> port 22
	cfg := Config{Host: "example.com", User: "deploy", SSHKey: "dummy"}
	if err := cfg.NormalizeAndValidate(); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.Protocol != ProtocolSFTP || cfg.Port != 22 {
		t.Fatalf("expected sftp:22, got %s:%d", cfg.Protocol, cfg.Port)
	}

	// FTPS -> port 21
	cfg = Config{Protocol: ProtocolFTPS, Host: "example.com", User: "deploy", Password: "secret"}
	if err := cfg.NormalizeAndValidate(); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.Port != 21 {
		t.Fatalf("expected port 21 for ftps, got %d", cfg.Port)
	}

	// FTP with custom port
	port, err := ParsePort("2121", 21)
	if err != nil || port != 2121 {
		t.Fatalf("expected port 2121, got %d (%v)", port, err)
	}
	if _, err := ParsePort("99999", 22); err == nil {
		t.Fatalf("expected invalid port error")
	}

	// Invalid protocol
	if _, err := ParseProtocol("rsync"); err == nil || !strings.Contains(err.Error(), "sftp, ftps, ftp") {
		t.Fatalf("expected allowed protocols error, got %v", err)
	}

	// Missing host/user/auth
	for _, bad := range []Config{
		{User: "u", Password: "p"},
		{Host: "h", Password: "p"},
		{Host: "h", User: "u"},
		{Protocol: ProtocolFTPS, Host: "h", User: "u"},
	} {
		if err := bad.NormalizeAndValidate(); err == nil {
			t.Errorf("expected validation error for %+v", bad)
		}
	}
}

func generateTestED25519Key(t *testing.T) (pemStr string, signer ssh.Signer, pubLine string) {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(priv, "")
	if err != nil {
		t.Fatal(err)
	}
	pemBytes := pem.EncodeToMemory(block)
	signer, err = ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	pubLine = strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey())))
	return string(pemBytes), signer, pubLine
}

func TestParseSSHSignerInlineAndFile(t *testing.T) {
	pemStr, _, _ := generateTestED25519Key(t)

	if _, err := parseSSHSigner(pemStr, ""); err != nil {
		t.Fatalf("inline PEM parse failed: %v", err)
	}

	keyPath := filepath.Join(t.TempDir(), "id_ed25519")
	if err := os.WriteFile(keyPath, []byte(pemStr), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := parseSSHSigner(keyPath, ""); err != nil {
		t.Fatalf("file path key parse failed: %v", err)
	}
}

func TestSFTPHostKeyVerificationAgainstInProcessServer(t *testing.T) {
	_, serverSigner, serverPub := generateTestED25519Key(t)
	_, wrongSigner, wrongPub := generateTestED25519Key(t)
	_ = wrongSigner
	clientPEM, clientSigner, _ := generateTestED25519Key(t)

	srvCfg := &ssh.ServerConfig{
		PublicKeyCallback: func(c ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			if bytes.Equal(key.Marshal(), clientSigner.PublicKey().Marshal()) {
				return nil, nil
			}
			return nil, os.ErrPermission
		},
	}
	srvCfg.AddHostKey(serverSigner)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				sshConn, _, _, err := ssh.NewServerConn(c, srvCfg)
				if err == nil {
					_ = sshConn.Close()
				}
			}(conn)
		}
	}()

	host, portStr, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := ParsePort(portStr, 22)

	// 1. Mismatched host key must be rejected.
	badSSH, err := buildSSHClientConfig(Config{
		Protocol: ProtocolSFTP,
		Host:     host,
		Port:     port,
		User:     "deploy",
		SSHKey:   clientPEM,
		HostKey:  host + " " + wrongPub,
	}, &bytes.Buffer{})
	if err != nil {
		t.Fatal(err)
	}
	if c, err := ssh.Dial("tcp", ln.Addr().String(), badSSH); err == nil {
		_ = c.Close()
		t.Fatalf("expected host key mismatch error")
	}

	// 2. Matching known_hosts line succeeds.
	goodSSH, err := buildSSHClientConfig(Config{
		Protocol: ProtocolSFTP,
		Host:     host,
		Port:     port,
		User:     "deploy",
		SSHKey:   clientPEM,
		HostKey:  host + " " + serverPub,
	}, &bytes.Buffer{})
	if err != nil {
		t.Fatal(err)
	}
	c, err := ssh.Dial("tcp", ln.Addr().String(), goodSSH)
	if err != nil {
		t.Fatalf("expected matching host key to connect, got: %v", err)
	}
	_ = c.Close()

	// 3. Unset host key logs a one-line notice and connects without prompts.
	var stderr bytes.Buffer
	openSSH, err := buildSSHClientConfig(Config{
		Protocol: ProtocolSFTP,
		Host:     host,
		Port:     port,
		User:     "deploy",
		SSHKey:   clientPEM,
	}, &stderr)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stderr.String(), "STELLO_HOST_KEY") {
		t.Fatalf("expected notice when STELLO_HOST_KEY is unset, got %q", stderr.String())
	}
	c2, err := ssh.Dial("tcp", ln.Addr().String(), openSSH)
	if err != nil {
		t.Fatalf("expected no-prompt connect when host key unset, got: %v", err)
	}
	_ = c2.Close()
}

func TestFTPHelpers(t *testing.T) {
	steps := ftpDirSteps("/home/user/public_html/assets")
	want := []string{"/home", "/home/user", "/home/user/public_html", "/home/user/public_html/assets"}
	if !slices.Equal(steps, want) {
		t.Fatalf("ftpDirSteps abs mismatch: got %v, want %v", steps, want)
	}

	relSteps := ftpDirSteps("a/b/c")
	wantRel := []string{"a", "a/b", "a/b/c"}
	if !slices.Equal(relSteps, wantRel) {
		t.Fatalf("ftpDirSteps rel mismatch: got %v, want %v", relSteps, wantRel)
	}

	if got := JoinRemote("/home/u/app/", "./.next/server.js"); got != "/home/u/app/.next/server.js" {
		t.Fatalf("JoinRemote mismatch: %q", got)
	}
	if got := JoinRemote("public_html", "tmp/restart.txt"); got != "public_html/tmp/restart.txt" {
		t.Fatalf("JoinRemote rel mismatch: %q", got)
	}

	if got := len(buildFTPDialOptions(Config{Protocol: ProtocolFTPS, Host: "ftp.example.com"})); got != 2 {
		t.Fatalf("expected explicit TLS option for ftps (2 dial options), got %d", got)
	}
	if got := len(buildFTPDialOptions(Config{Protocol: ProtocolFTP, Host: "ftp.example.com"})); got != 1 {
		t.Fatalf("expected plain dial option for ftp (1 dial option), got %d", got)
	}
}
