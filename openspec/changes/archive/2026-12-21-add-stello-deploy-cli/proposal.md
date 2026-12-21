# Proposal

## Why

Stello currently targets VPS servers with full Docker access and does not cover shared hosting or cPanel environments where users otherwise manually zip, upload, unzip, and touch `tmp/restart.txt`. Adding a tiny, standalone, app-agnostic CLI binary (`stello-deploy`) lets developers deploy any build folder directly from GitHub Actions or a local machine over SFTP or FTP/FTPS with fast incremental syncing.

## What Changes

- **New standalone CLI binary (`cmd/stello-deploy`)**:
  - Invoked as `stello-deploy <src> <dest> [flags]` with a minimal flag surface (`--protocol`, `--exclude`, `--delete`, `--restart`, `--dry-run`, `--version`) and secrets/connection settings read from environment variables (`STELLO_HOST`, `STELLO_USER`, `STELLO_SSH_KEY`, `STELLO_PASSWORD`, optional `STELLO_PORT`, optional `STELLO_HOST_KEY`).
  - Uses **SFTP (SSH)** by default (port `22`) with private key (inline PEM or file path) or password auth, and supports **`ftps`** (FTP over explicit TLS, port `21`) and **`ftp`** (plain FTP, port `21`) for cPanel hosts that disable SSH.
  - Connects out of the box in CI without requiring manual `known_hosts` setup; verifies SSH host keys automatically whenever `STELLO_HOST_KEY` is provided.
- **Manifest-based incremental sync (`internal/deploy`)**:
  - Downloads `<dest>/.htstello-sync.json` once per run (the `.ht` prefix is blocked from HTTP automatically by Apache and LiteSpeed on cPanel, including inside `public_html`), hashes local `<src>` files with SHA-256, and uploads only new or modified files.
  - Keeps dotfiles (such as `.next/` and `.htaccess`) by default while always ignoring `.git` and `.htstello-sync.json`.
  - Applies repeatable `--exclude <glob>` rules to both upload and deletion so remote symlinks or runtime artifacts (such as cPanel's `node_modules` symlink for Next.js standalone) are never overwritten or deleted.
  - Supports manifest-scoped `--delete` that removes only remote files previously recorded in `.htstello-sync.json` that no longer exist in `<src>`, leaving untracked server files (user uploads, `.env`, `.htaccess`, `.well-known/`) untouched.
  - Persists only successfully uploaded files back to `.htstello-sync.json` so interrupted transfers resume cleanly.
  - Supports `--restart` to ensure `<dest>/tmp` exists and write a fresh UTC timestamp to `<dest>/tmp/restart.txt` (Phusion Passenger restart trigger).
- **Release & documentation integration**:
  - Cross-compile static `stello-deploy-<os>-<arch>` binaries alongside `stello-<os>-<arch>` in `.github/workflows/release.yml` and include them in `checksums.txt`.
  - Document `stello-deploy` usage and a GitHub Actions workflow example in `README.md`.

## Capabilities

### New Capabilities
- `remote-file-deploy`: Standalone app-agnostic CLI for incremental file deployment over SFTP/FTPS/FTP using a remote SHA-256 manifest (`.htstello-sync.json`), bidirectional `--exclude` protection, manifest-scoped `--delete`, dry-run planning, and optional Passenger `--restart`.

### Modified Capabilities
<!-- None — existing `update-notifications` capability is unchanged. -->

## Impact

- `cmd/stello-deploy/` — new standalone CLI entrypoint and CLI tests.
- `internal/deploy/` — new transport abstraction, SFTP and FTPS/FTP clients, local SHA-256 scanner, manifest engine, sync planner/executor, and unit tests.
- `go.mod` / `go.sum` — add pure-Go SFTP (`github.com/pkg/sftp`) and FTP/FTPS (`github.com/jlaffaye/ftp`) client libraries (reusing existing `golang.org/x/crypto/ssh`).
- `.github/workflows/release.yml` — add `stello-deploy` build loop for `linux/amd64`, `linux/arm64`, `darwin/amd64`, `darwin/arm64`.
- `README.md` — add a concise Shared Hosting / cPanel (`stello-deploy`) section with GitHub Actions examples.
- Zero changes to the `stello` server binary, SQLite schema, web UI, or existing deployment workflows.
