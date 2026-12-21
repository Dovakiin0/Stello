# Tasks

## 1. Dependencies & Transport Interface

- [x] 1.1 Add pure-Go SFTP (`github.com/pkg/sftp`) and FTP/FTPS (`github.com/jlaffaye/ftp`) modules to `go.mod` / `go.sum` and verify `go mod tidy && go list ./...` succeeds without pulling CGO dependencies.
- [x] 1.2 Define `Transport` interface, shared config types (`Protocol`, `Config`, `Options`), and protocol/port validation in `internal/deploy/transport.go` with unit tests verifying defaults (`sftp`→22, `ftps`/`ftp`→21), `STELLO_PORT` override, and invalid protocol rejection via `go test -count=1 ./internal/deploy/...`.

## 2. Scanner, Excludes, Manifest & Sync Engine

- [x] 2.1 Implement local directory scanner, SHA-256 hashing, dotfile inclusion, hard-ignored `.git` / `.htstello-sync.json`, local symlink skipping, and bidirectional `--exclude` glob matching in `internal/deploy/manifest.go`; verify unit tests cover dotfiles (`.next/`, `.htaccess`), `.git`, bare segment excludes (`node_modules`), and root-anchored path excludes (`public/uploads`) via `go test -count=1 ./internal/deploy/...`.
- [x] 2.2 Implement manifest load/save (`.htstello-sync.json` temp-write + rename with fallback overwrite), diff planner, concurrent upload execution (bounded pool when `SupportsConcurrency()` is true, sequential otherwise), partial-failure manifest persistence, manifest-scoped `--delete`, `--dry-run`, and `--restart` (`<dest>/tmp/restart.txt` UTC timestamp) in `internal/deploy/sync.go`; verify with an in-memory/mock `Transport` test suite in `internal/deploy/sync_test.go` covering first deploy, incremental skip, mid-batch failure resume, manifest-scoped delete vs. untracked remote files, excluded remote protection, dry-run zero-writes, and restart-on-success/skip-on-failure.

## 3. SFTP and FTPS/FTP Transports

- [x] 3.1 Implement `internal/deploy/sftp.go` over `golang.org/x/crypto/ssh` and `github.com/pkg/sftp` supporting inline PEM `STELLO_SSH_KEY`, file-path `STELLO_SSH_KEY`, `STELLO_PASSWORD`, optional `STELLO_HOST_KEY` verification (`known_hosts` or `<alg> <key>` format), and permissive no-prompt default with stderr notice; verify key parsing and host-key verification with unit tests (including mismatch rejection against an in-process SSH test listener) via `go test -count=1 ./internal/deploy/...`.
- [x] 3.2 Implement `internal/deploy/ftp.go` using `github.com/jlaffaye/ftp` supporting explicit TLS (`ftps`) and plain FTP (`ftp`), recursive remote `MkdirAll`, `ReadFile`, `WriteFile`, `Remove`, and `Rename`; verify remote path normalization and client construction with unit tests via `go test -count=1 ./internal/deploy/...`.

## 4. `stello-deploy` CLI Entrypoint

- [x] 4.1 Implement `cmd/stello-deploy/main.go` accepting `<src> <dest>` with flags before or after positional arguments (`--protocol`, repeatable `--exclude`, `--delete`, `--restart`, `--dry-run`, `--version`, `--help`), reading `STELLO_HOST`, `STELLO_USER`, `STELLO_SSH_KEY`, `STELLO_PASSWORD`, `STELLO_PORT`, `STELLO_HOST_KEY`, printing concise progress/summary output, and exiting non-zero on missing inputs or transfer errors; verify with unit tests in `cmd/stello-deploy/main_test.go` covering flag-after-positional parsing, `--version`, missing args/env errors, and end-to-end mocked run via `go test -count=1 ./cmd/stello-deploy/...`.

## 5. Release Pipeline & Documentation

- [x] 5.1 Update `.github/workflows/release.yml` to cross-compile static `stello-deploy-${goos}-${goarch}` binaries (`CGO_ENABLED=0`) alongside `stello-${goos}-${goarch}` for all 4 targets and include them in `checksums.txt`; verify local static build succeeds via `CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.version=test" -o /tmp/stello-deploy-check ./cmd/stello-deploy && /tmp/stello-deploy-check --version && rm -f /tmp/stello-deploy-check`.
- [x] 5.2 Add a concise **Shared Hosting / cPanel (`stello-deploy`)** section to `README.md` covering env vars, flags, `.htstello-sync.json`, GitHub Actions `concurrency:` tip, and a Next.js standalone example (`--exclude node_modules --delete --restart`); verify Markdown links and anchors are valid.

## 6. Verification

- [x] 6.1 Run `go vet ./... && go test -count=1 ./...` and confirm `stello-deploy` does not import SQLite/WebAuthn packages (`go list -deps ./cmd/stello-deploy | grep -E 'sqlite|webauthn'` returns no matches).

## Workflow follow-up

- Archive the change after implementation and review are complete.
