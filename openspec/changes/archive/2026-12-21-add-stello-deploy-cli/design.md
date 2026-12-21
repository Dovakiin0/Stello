# Design

## Context

See [proposal.md](proposal.md) for motivation and [specs/remote-file-deploy/spec.md](specs/remote-file-deploy/spec.md) for behavioral requirements.

Relevant repository facts:
- `go.mod` targets `go 1.26.9` and already includes `golang.org/x/crypto v0.59.0` (which provides `golang.org/x/crypto/ssh`).
- `.github/workflows/release.yml` cross-compiles static `CGO_ENABLED=0` binaries for `linux/amd64`, `linux/arm64`, `darwin/amd64`, and `darwin/arm64` and generates `checksums.txt` via `sha256sum stello-* > checksums.txt`.
- Existing server packages (`internal/db`, `internal/web`, `internal/reconciler`) pull in `modernc.org/sqlite`, `go-webauthn/webauthn`, `pquerna/otp`, and `go-qrcode`.

## Goals / Non-Goals

**Goals:**
- Ship a small, self-contained, zero-CGO `stello-deploy` binary (`cmd/stello-deploy`) that imports zero Stello server/SQLite/WebAuthn packages.
- Keep developer ergonomics minimal: 2 positional args (`<src> <dest>`), 3 required secrets in env vars, 6 flags.
- Make incremental deploys fast and safe on both SFTP and FTP/FTPS via a single remote SHA-256 manifest (`.htstello-sync.json`).
- Keep the sync engine fully unit-testable in Go without needing a live cPanel server.

**Non-Goals:**
- Framework-specific build steps (running `npm build`, copying Next.js `.next/static`, or executing remote `npm install` via SSH shell — shared hosts frequently disable SSH shell).
- Storing or managing cPanel credentials inside the Stello web dashboard or SQLite database.
- Interactive TUI prompts or config-file DSLs.

## Decisions

### 1. Separate binary (`cmd/stello-deploy`) + isolated package (`internal/deploy`)
Put the entrypoint in `cmd/stello-deploy/main.go` and the reusable logic in `internal/deploy/`.
- *Rationale:* GitHub Actions runners download only `stello-deploy-linux-amd64` without dragging in SQLite or WebAuthn, while sharing `go.mod`, CI tests, and `.github/workflows/release.yml`. Because `release.yml` already runs `sha256sum stello-* > checksums.txt`, `stello-deploy-*` artifacts are automatically covered by checksums.
- *Alternative considered:* Subcommand `stello deploy` inside `cmd/stello/cli.go`. Rejected per user preference for a lightweight standalone CI binary.

### 2. Pure-Go transport libraries behind a small `Transport` interface
Add `github.com/pkg/sftp` (over existing `golang.org/x/crypto/ssh`) and `github.com/jlaffaye/ftp` (with explicit TLS via `ftp.DialWithExplicitTLS` for `ftps` and plain dial for `ftp`), both pure Go (`CGO_ENABLED=0` compatible).

Define a minimal `Transport` interface in `internal/deploy/transport.go`:
```go
type Transport interface {
    ReadFile(remotePath string) ([]byte, error) // returns os.ErrNotExist when absent
    WriteFile(remotePath string, data io.Reader, size int64) error
    Remove(remotePath string) error             // ignores missing file on delete
    MkdirAll(remoteDir string) error
    Rename(oldPath, newPath string) error
    SupportsConcurrency() bool
    Close() error
}
```
- *Rationale:* Lets `sync.go` and `manifest.go` be tested exhaustively against a fast in-memory or tempdir mock transport (including mid-batch failure injection, symlink preservation, and dry-run assertions) without external network dependencies.
- *Concurrency:* SFTP multiplexes cleanly over one SSH connection, so `SupportsConcurrency()` returns `true` and uploads run with a bounded worker pool (e.g., 4 workers, with a directory-creation cache/mutex so `MkdirAll` is called once per unique remote directory). FTP/FTPS control connections are single-stream, so `SupportsConcurrency()` returns `false` and transfers run sequentially.

### 3. Manifest filename `.htstello-sync.json` and schema
Store the manifest at `<dest>/.htstello-sync.json` with a compact versioned JSON schema:
```json
{
  "version": 1,
  "files": {
    "index.html": "<64-hex-sha256>",
    ".next/server.js": "<64-hex-sha256>"
  }
}
```
- *Rationale:* Standard cPanel web servers (Apache and LiteSpeed) block HTTP access to `.ht*` files by default (`<Files "^\.ht"> Require all denied`), preventing file-tree disclosure even when `<dest>` is `public_html`, while still working for FTP accounts chrooted strictly to `public_html`.
- *Atomic-with-fallback write:* Write to `.htstello-sync.json.tmp` and `Rename` to `.htstello-sync.json`; if a quirky FTP server rejects renaming over an existing file, fall back to direct `WriteFile` of `.htstello-sync.json` and best-effort removal of `.htstello-sync.json.tmp`.
- *Partial-failure resume:* Track `nextManifest` starting from the downloaded remote manifest, mutating each entry only as its upload or delete succeeds, and flush `nextManifest` on completion OR after any partial-batch error (when at least one transfer succeeded) before returning the error.

### 4. Exclude matching semantics
Support repeatable `--exclude <pattern>` (and comma-free repeated flags so globs stay unambiguous). Match patterns against normalized `/` relative paths:
- Bare segment patterns like `node_modules` or `*.log` match any path segment or basename (so `--exclude node_modules` skips `node_modules`, `node_modules/...`, and nested `apps/web/node_modules/...`).
- Path patterns containing `/` (like `public/uploads` or `dist/*.map`) match from the `<src>` root (and any descendant under a matched directory prefix).
- Always hard-ignore `.git` (and `.git/...`) and `.htstello-sync.json` (plus `.htstello-sync.json.tmp`).
- Apply the same matcher during local scan AND before evaluating any `--delete` candidate from the manifest.
- *Symlinks inside `<src>`*: Skip local symlinks (or follow? Default: skip symlinks in `<src>` with a clear warning rather than failing or dereferencing `node_modules` unexpectedly; note regular files are hashed and uploaded).

### 5. SFTP auth & host key handling
- `STELLO_SSH_KEY`: If the trimmed value contains `-----BEGIN` (PEM key content from GitHub Secrets), parse directly via `ssh.ParsePrivateKey`; otherwise treat it as a filesystem path and read the file.
- `STELLO_PASSWORD`: Used for `ftps`/`ftp`, and as password auth method (or fallback) for `sftp`.
- `STELLO_HOST_KEY`: When set, parse via `ssh.ParseAuthorizedKey` (supporting either `<host> <alg> <key>` known_hosts lines or `<alg> <key>` format) and enforce `ssh.FixedHostKey`. When unset, use `ssh.InsecureIgnoreHostKey()` and emit a single stderr notice so GitHub Actions works out of the box with zero extra secret setup.

### 6. Restart trigger (`--restart`)
After all uploads, deletes, and manifest persistence succeed (and only when `--dry-run` is false), call `MkdirAll("<dest>/tmp")` and `WriteFile("<dest>/tmp/restart.txt", "<RFC3339Nano UTC timestamp>\n")`. Writing a fresh timestamp guarantees both content change and mtime bump even on FTP servers that ignore empty-file overwrites.

## Risks / Trade-offs

- **Risk:** FTPS servers on shared hosting sometimes use self-signed or mismatched host certificates (e.g., hosting provider hostname vs. customer domain) → **Mitigation:** For `ftps`, verify TLS certificates by default using system roots; if users encounter a provider cert mismatch, document connecting via the cPanel server's canonical hostname (matching its cert) rather than adding obscure TLS flags upfront.
- **Risk:** Users pass flags *after* positional arguments (e.g., `stello-deploy ./.next/standalone /home/u/app --exclude node_modules --delete --restart`), whereas Go's stdlib `flag.FlagSet.Parse` stops at the first positional arg! → **Mitigation:** Parse flags flexibly (reorder flags before positional args in `cmd/stello-deploy` or use a tiny two-pass arg splitter) so **both** `stello-deploy [flags] <src> <dest>` and `stello-deploy <src> <dest> [flags]` work seamlessly! *(Critical UX catch!)*
- **Risk:** Two concurrent CI jobs deploying to the same `<dest>` simultaneously could race on `.htstello-sync.json` → **Mitigation:** Document GitHub Actions `concurrency:` group best practice in `README.md`.
- **Risk:** Deleted directories left empty on remote after `--delete` → **Mitigation:** Leave empty parent directories alone in v1 (avoiding accidental removal of remote mount points or symlinked dirs); keeps transport surface minimal and safe.
