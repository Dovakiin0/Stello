# remote-file-deploy Specification

## Purpose

Provides a standalone, app-agnostic CLI (`stello-deploy`) that incrementally transfers local build directories to shared hosting or cPanel destinations over SFTP, FTPS, or FTP using a remote SHA-256 sync manifest.

## Requirements

### Requirement: Minimal CLI interface and environment configuration
The `stello-deploy` CLI SHALL accept `<src> <dest>` positional arguments and a concise flag set (`--protocol`, `--exclude`, `--delete`, `--restart`, `--dry-run`, `--version`, `--help`) while reading connection credentials from environment variables (`STELLO_HOST`, `STELLO_USER`, `STELLO_SSH_KEY`, `STELLO_PASSWORD`, optional `STELLO_PORT`, optional `STELLO_HOST_KEY`).

#### Scenario: Missing required arguments or environment variables
- **WHEN** `stello-deploy` is invoked without `<src>` and `<dest>`, or without `STELLO_HOST` or `STELLO_USER`
- **THEN** the CLI prints a clear error message to stderr and exits with a non-zero status code without opening a remote connection

#### Scenario: Version flag prints version and exits
- **WHEN** `stello-deploy --version` is invoked
- **THEN** the CLI prints `stello-deploy <version>` to stdout and exits with status 0

### Requirement: Protocol selection and authentication
The CLI SHALL default to `sftp` on port 22 and support `--protocol ftps` (explicit TLS on port 21) and `--protocol ftp` (plain FTP on port 21), honoring `STELLO_PORT` when set. For SFTP, the CLI SHALL accept `STELLO_SSH_KEY` (either inline PEM text or a path to a private key file) or `STELLO_PASSWORD`; when `STELLO_HOST_KEY` is provided it SHALL verify the server host key against it, and when unset it SHALL connect without interactive prompts while logging a one-line notice.

#### Scenario: SFTP connects with inline SSH key in CI
- **WHEN** `--protocol` is omitted (or `sftp`), `STELLO_HOST`, `STELLO_USER`, and inline `STELLO_SSH_KEY` are set, and `STELLO_HOST_KEY` is unset
- **THEN** the CLI logs a non-blocking notice and authenticates over SFTP on port 22 using the provided private key

#### Scenario: SFTP verifies pinned host key when provided
- **WHEN** `STELLO_HOST_KEY` is set and the remote server presents a non-matching host key
- **THEN** the CLI rejects the connection with a host key mismatch error before transferring any files

#### Scenario: FTPS fallback for hosts without SSH
- **WHEN** `--protocol ftps` is passed with `STELLO_HOST`, `STELLO_USER`, and `STELLO_PASSWORD`
- **THEN** the CLI connects on port 21 (or `STELLO_PORT`) using explicit TLS (`AUTH TLS`)

#### Scenario: Invalid protocol rejected
- **WHEN** `--protocol` is given an unsupported value
- **THEN** the CLI prints an error naming the allowed protocols (`sftp`, `ftps`, `ftp`) and exits non-zero

### Requirement: Local scan and bidirectional exclude protection
The CLI SHALL recursively hash files in `<src>` with SHA-256, include dotfiles (such as `.next/` and `.htaccess`) by default, always skip `.git` and `.htstello-sync.json`, and apply repeatable `--exclude <glob>` patterns to both uploads and deletions so excluded remote files or symlinks (such as `node_modules`) are never overwritten or deleted.

#### Scenario: Dotfiles included while `.git` and manifest are skipped
- **WHEN** `<src>` contains `.next/server.js`, `.htaccess`, `.git/HEAD`, and `.htstello-sync.json`
- **THEN** `.next/server.js` and `.htaccess` are included in the sync plan while `.git/HEAD` and `.htstello-sync.json` are excluded

#### Scenario: Excluded `node_modules` protected on both local and remote
- **WHEN** `--exclude node_modules` and `--delete` are passed and `<src>/node_modules/pkg/index.js` exists locally while `<dest>/node_modules` exists remotely
- **THEN** no files under `node_modules` are uploaded and no remote paths under `node_modules` are deleted

### Requirement: Manifest-based incremental sync with partial-failure resume
The CLI SHALL download `<dest>/.htstello-sync.json` once at the start of a run (treating a missing manifest as an empty first deploy), compare its SHA-256 entries against `<src>` in memory, upload only new or changed files, and write the updated manifest back with only files that succeeded so interrupted runs resume cleanly.

#### Scenario: Unchanged files are skipped
- **WHEN** a file in `<src>` has the same relative path and SHA-256 hash as in `<dest>/.htstello-sync.json`
- **THEN** the CLI skips uploading that file

#### Scenario: Changed and new files are uploaded and recorded
- **WHEN** a file in `<src>` is missing from `.htstello-sync.json` or has a different SHA-256 hash
- **THEN** the CLI creates parent remote directories as needed, uploads the file, and updates `.htstello-sync.json` with its new hash

#### Scenario: Partial upload failure preserves progress
- **WHEN** an upload fails partway through a batch after earlier files succeeded
- **THEN** the CLI writes `.htstello-sync.json` containing the previously synced entries plus only the files that uploaded successfully, and exits with a non-zero status code

### Requirement: Manifest-scoped remote deletion
When `--delete` is passed, the CLI SHALL remove only remote files previously recorded in `<dest>/.htstello-sync.json` that no longer exist in `<src>` and do not match any `--exclude` pattern, leaving untracked remote files untouched. When `--delete` is omitted, no remote files SHALL be deleted.

#### Scenario: Removed tracked file deleted with `--delete`
- **WHEN** `--delete` is passed and `old.js` was in `.htstello-sync.json` but is no longer in `<src>`
- **THEN** the CLI deletes `<dest>/old.js` and removes `old.js` from `.htstello-sync.json`

#### Scenario: Untracked remote files remain untouched with `--delete`
- **WHEN** `--delete` is passed and `<dest>/uploads/user.png` exists on the server but was never recorded in `.htstello-sync.json`
- **THEN** the CLI leaves `<dest>/uploads/user.png` untouched

#### Scenario: Additive deploy without `--delete`
- **WHEN** `--delete` is omitted and `old.js` was in `.htstello-sync.json` but is no longer in `<src>`
- **THEN** the CLI does not delete `<dest>/old.js`

### Requirement: Dry-run preview
When `--dry-run` is passed, the CLI SHALL compute and print the planned uploads, skips, deletes, and restart action without modifying any remote files, the remote manifest, or `tmp/restart.txt`.

#### Scenario: Dry-run performs no remote writes
- **WHEN** `--dry-run` is passed alongside `--delete` and `--restart`
- **THEN** the CLI prints the summary of files that would be uploaded, skipped, and deleted plus the restart action, and performs zero remote writes, deletes, or manifest updates

### Requirement: Passenger restart trigger
When `--restart` is passed (and `--dry-run` is not set) and the transfer succeeds, the CLI SHALL ensure `<dest>/tmp` exists and write a fresh UTC timestamp to `<dest>/tmp/restart.txt`.

#### Scenario: Successful deploy triggers Passenger restart
- **WHEN** `--restart` is passed and all uploads and deletes succeed
- **THEN** the CLI ensures `<dest>/tmp` exists and writes a non-empty UTC timestamp payload to `<dest>/tmp/restart.txt`

#### Scenario: Failed deploy skips restart
- **WHEN** `--restart` is passed and an upload fails
- **THEN** the CLI does not write `<dest>/tmp/restart.txt`
