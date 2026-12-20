package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strings"
	"syscall"
	"time"
)

const defaultUpdateScriptURL = "https://raw.githubusercontent.com/Dovakiin0/Stello/refs/heads/master/deploy/update.sh"

type cliDeps struct {
	goos       string
	geteuid    func() int
	getenv     func(string) string
	httpClient *http.Client
	runCmd     func(ctx context.Context, name string, args []string, stdin io.Reader, stdout, stderr io.Writer) error
	stdin      io.Reader
	stdout     io.Writer
	stderr     io.Writer
}

func defaultCLIDeps() cliDeps {
	return cliDeps{
		goos:       runtime.GOOS,
		geteuid:    os.Geteuid,
		getenv:     os.Getenv,
		httpClient: &http.Client{Timeout: 30 * time.Second},
		runCmd: func(ctx context.Context, name string, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
			cmd := exec.CommandContext(ctx, name, args...)
			cmd.Stdin = stdin
			cmd.Stdout = stdout
			cmd.Stderr = stderr
			return cmd.Run()
		},
		stdin:  os.Stdin,
		stdout: os.Stdout,
		stderr: os.Stderr,
	}
}

// handleCLI processes CLI subcommands before server startup.
// It returns (true, exitCode) when a CLI command or help/error was handled.
func handleCLI(args []string, version string, deps cliDeps) (bool, int) {
	if len(args) == 0 {
		return false, 0
	}

	switch args[0] {
	case "upgrade":
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
		defer stop()
		if err := runUpgrade(ctx, args[1:], deps); err != nil {
			fmt.Fprintf(deps.stderr, "stello upgrade: %v\n", err)
			return true, 1
		}
		return true, 0
	case "version":
		fmt.Fprintf(deps.stdout, "stello %s\n", version)
		return true, 0
	case "help", "-h", "--help":
		printRootUsage(deps.stdout)
		return true, 0
	default:
		if !strings.HasPrefix(args[0], "-") {
			fmt.Fprintf(deps.stderr, "stello: unknown command %q\n\n", args[0])
			printRootUsage(deps.stderr)
			return true, 2
		}
		return false, 0
	}
}

func runUpgrade(ctx context.Context, args []string, deps cliDeps) error {
	var (
		targetVersion   string
		force           bool
		allowUnverified bool
	)

	fs := flag.NewFlagSet("stello upgrade", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&targetVersion, "version", "", "Release tag to install (e.g. v1.5.0)")
	fs.StringVar(&targetVersion, "v", "", "Release tag to install (shorthand)")
	fs.BoolVar(&force, "force", false, "Reinstall even if already on the target version")
	fs.BoolVar(&force, "f", false, "Reinstall even if already on the target version (shorthand)")
	fs.BoolVar(&allowUnverified, "allow-unverified", false, "Skip checksum verification if checksums.txt is unavailable")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			printUpgradeUsage(deps.stdout)
			return nil
		}
		return fmt.Errorf("%w (run 'stello upgrade --help' for usage)", err)
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q (run 'stello upgrade --help' for usage)", fs.Arg(0))
	}

	if deps.goos != "linux" {
		return fmt.Errorf("only supported on Linux systemd installations (current OS: %s)", deps.goos)
	}

	if targetVersion == "" {
		if envVer := strings.TrimSpace(deps.getenv("STELLO_VERSION")); envVer != "" {
			targetVersion = envVer
		}
	}

	scriptURL := updateScriptURL(deps.getenv("STELLO_REPO"))
	fmt.Fprintf(deps.stdout, "Downloading updater from %s...\n", scriptURL)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, scriptURL, nil)
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	resp, err := deps.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("fetch update script: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("fetch update script: HTTP %s", resp.Status)
	}

	scriptBody, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return fmt.Errorf("read update script: %w", err)
	}

	tmpFile, err := os.CreateTemp("", "stello-update-*.sh")
	if err != nil {
		return fmt.Errorf("create temp script: %w", err)
	}
	tmpPath := tmpFile.Name()
	defer os.Remove(tmpPath)

	if _, err := tmpFile.Write(scriptBody); err != nil {
		_ = tmpFile.Close()
		return fmt.Errorf("write temp script: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		return fmt.Errorf("close temp script: %w", err)
	}

	scriptArgs := []string{tmpPath}
	if targetVersion != "" {
		scriptArgs = append(scriptArgs, "--version", targetVersion)
	}
	if force {
		scriptArgs = append(scriptArgs, "--force")
	}
	if allowUnverified {
		scriptArgs = append(scriptArgs, "--allow-unverified")
	}

	cmdName := "bash"
	cmdArgs := scriptArgs
	if deps.geteuid() != 0 {
		cmdName = "sudo"
		cmdArgs = append([]string{"bash"}, scriptArgs...)
	}

	return deps.runCmd(ctx, cmdName, cmdArgs, deps.stdin, deps.stdout, deps.stderr)
}

func updateScriptURL(repo string) string {
	repo = strings.Trim(strings.TrimSpace(repo), "/")
	if repo == "" {
		return defaultUpdateScriptURL
	}
	return fmt.Sprintf("https://raw.githubusercontent.com/%s/refs/heads/master/deploy/update.sh", repo)
}

func printRootUsage(w io.Writer) {
	fmt.Fprint(w, `Stello — Lightweight Docker Compose GitOps & Secrets Manager

Usage:
  stello [server flags]
  stello <command> [flags]

Commands:
  upgrade     Upgrade the Stello systemd installation from GitHub Releases
  version     Print version and exit
  help        Show this help message

Server Flags:
  --addr string             HTTP listen address (default "127.0.0.1:8080")
  --data-dir string         Data directory for SQLite, master key, and cloned repos (default "./data")
  --base-url string         Public base URL for webhook links
  --ingress-domain string   Dashboard domain to enable built-in Caddy HTTPS ingress on first boot
  --trust-proxy             Trust X-Forwarded-Proto and X-Forwarded-For from non-loopback proxies
  --version                 Print version and exit
`)
}

func printUpgradeUsage(w io.Writer) {
	fmt.Fprint(w, `Upgrade the Stello systemd installation from GitHub Releases.

Usage:
  stello upgrade [flags]

Flags:
  -v, --version string     Release tag to install (e.g. v1.5.0; defaults to latest)
  -f, --force              Reinstall even if already on the target version
      --allow-unverified   Skip SHA-256 checksum verification if checksums.txt is unavailable
  -h, --help               Show this help message
`)
}
