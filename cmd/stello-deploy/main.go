package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/Dovakiin0/Stello/v2/internal/deploy"
)

var version = "dev"

type stringSlice []string

func (s *stringSlice) String() string { return strings.Join(*s, ",") }
func (s *stringSlice) Set(v string) error {
	*s = append(*s, v)
	return nil
}

type cliDeps struct {
	getenv func(string) string
	dial   func(deploy.Config, io.Writer) (deploy.Transport, error)
	stdout io.Writer
	stderr io.Writer
}

func defaultDeps() cliDeps {
	return cliDeps{
		getenv: os.Getenv,
		dial:   deploy.Dial,
		stdout: os.Stdout,
		stderr: os.Stderr,
	}
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	os.Exit(run(ctx, os.Args[1:], version, defaultDeps()))
}

func run(ctx context.Context, args []string, ver string, deps cliDeps) int {
	var (
		protocolRaw string
		excludes    stringSlice
		allowDelete bool
		restart     bool
		dryRun      bool
		showVersion bool
	)

	flags, positionals := splitArgs(args)

	fs := flag.NewFlagSet("stello-deploy", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&protocolRaw, "protocol", string(deploy.ProtocolSFTP), "Transfer protocol: sftp (default), ftps, or ftp")
	fs.Var(&excludes, "exclude", "Glob pattern to exclude from upload and delete (repeatable)")
	fs.BoolVar(&allowDelete, "delete", false, "Delete remote files previously tracked in .htstello-sync.json that are no longer in <src>")
	fs.BoolVar(&restart, "restart", false, "Update <dest>/tmp/restart.txt after upload to trigger Passenger restart")
	fs.BoolVar(&dryRun, "dry-run", false, "Preview planned uploads, skips, deletes, and restart without changing remote")
	fs.BoolVar(&showVersion, "version", false, "Print version and exit")

	if err := fs.Parse(flags); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			printUsage(deps.stdout)
			return 0
		}
		fmt.Fprintf(deps.stderr, "stello-deploy: %v\n\n", err)
		printUsage(deps.stderr)
		return 2
	}

	if showVersion {
		fmt.Fprintf(deps.stdout, "stello-deploy %s\n", ver)
		return 0
	}

	if len(positionals) == 1 && positionals[0] == "help" {
		printUsage(deps.stdout)
		return 0
	}
	if len(positionals) != 2 {
		fmt.Fprintf(deps.stderr, "stello-deploy: expected <src> and <dest> arguments\n\n")
		printUsage(deps.stderr)
		return 2
	}

	proto, err := deploy.ParseProtocol(protocolRaw)
	if err != nil {
		fmt.Fprintf(deps.stderr, "stello-deploy: %v\n", err)
		return 2
	}
	port, err := deploy.ParsePort(deps.getenv("STELLO_PORT"), deploy.DefaultPort(proto))
	if err != nil {
		fmt.Fprintf(deps.stderr, "stello-deploy: %v\n", err)
		return 2
	}

	cfg := deploy.Config{
		Protocol: proto,
		Host:     deps.getenv("STELLO_HOST"),
		Port:     port,
		User:     deps.getenv("STELLO_USER"),
		Password: deps.getenv("STELLO_PASSWORD"),
		SSHKey:   deps.getenv("STELLO_SSH_KEY"),
		HostKey:  deps.getenv("STELLO_HOST_KEY"),
	}
	if err := cfg.NormalizeAndValidate(); err != nil {
		fmt.Fprintf(deps.stderr, "stello-deploy: %v\n", err)
		return 2
	}

	tr, err := deps.dial(cfg, deps.stderr)
	if err != nil {
		fmt.Fprintf(deps.stderr, "stello-deploy: %v\n", err)
		return 1
	}
	defer tr.Close()

	_, err = deploy.Run(ctx, tr, deploy.Options{
		Src:      positionals[0],
		Dest:     positionals[1],
		Excludes: excludes,
		Delete:   allowDelete,
		Restart:  restart,
		DryRun:   dryRun,
		Stdout:   deps.stdout,
		Stderr:   deps.stderr,
	})
	if err != nil {
		fmt.Fprintf(deps.stderr, "stello-deploy: %v\n", err)
		return 1
	}
	return 0
}

// splitArgs separates flags (including those passed after <src> <dest>) from
// positional arguments so stdlib flag.FlagSet accepts both orderings.
func splitArgs(args []string) (flags, positionals []string) {
	valueFlags := map[string]bool{
		"-protocol":  true,
		"--protocol": true,
		"-exclude":   true,
		"--exclude":  true,
	}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			positionals = append(positionals, args[i+1:]...)
			break
		}
		if strings.HasPrefix(arg, "-") && arg != "-" {
			flags = append(flags, arg)
			if valueFlags[arg] && !strings.Contains(arg, "=") && i+1 < len(args) {
				i++
				flags = append(flags, args[i])
			}
			continue
		}
		positionals = append(positionals, arg)
	}
	return flags, positionals
}

func printUsage(w io.Writer) {
	fmt.Fprint(w, `stello-deploy — Incremental SFTP/FTPS/FTP file deployer for shared hosting & cPanel

Usage:
  stello-deploy <src> <dest> [flags]

Flags:
  --protocol <name>   sftp (default), ftps (explicit TLS), or ftp (plain)
  --exclude <glob>    Exclude pattern for both upload and delete (repeatable)
  --delete            Remove remote files previously in .htstello-sync.json
                      that no longer exist in <src>
  --restart           Update <dest>/tmp/restart.txt (Passenger reload)
  --dry-run           Preview upload / skip / delete plan without remote writes
  --version           Print version and exit
  -h, --help          Show this help message

Environment Variables:
  STELLO_HOST         Remote host (required)
  STELLO_USER         SSH / FTP username (required)
  STELLO_SSH_KEY      Private key contents or file path (SFTP)
  STELLO_PASSWORD     Password (FTPS/FTP, or SFTP password fallback)
  STELLO_PORT         Port override (default: 22 sftp, 21 ftps/ftp)
  STELLO_HOST_KEY     Optional SSH known_hosts line for host key pinning
`)
}
