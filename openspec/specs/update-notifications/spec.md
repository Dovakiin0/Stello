# update-notifications Specification

## Purpose

Checks GitHub Releases for newer versions of Stello, surfaces non-blocking update indicators in the dashboard, and presents accurate operator upgrade commands in Settings.

## Requirements

### Requirement: Cached release update check
The system SHALL query the latest GitHub Release for Stello, cache successful results for 1 hour and error results for 5 minutes, and compare versions semantically while ignoring `dev` builds and prerelease suffixes.

#### Scenario: Newer release detected
- **WHEN** the running version is a release semver (for example `v1.3.5`) and GitHub returns a higher release tag (for example `v1.4.0`)
- **THEN** the system reports `UpdateAvailable` as true and records the release tag and URL

#### Scenario: Development build skips update indicator
- **WHEN** the running version is `dev` or empty
- **THEN** the cached update indicator reports false

#### Scenario: Forced refresh bypasses cache
- **WHEN** an operator loads Settings with `?check=1`
- **THEN** the system fetches the latest release metadata immediately instead of reusing the cached result

### Requirement: Sidebar and Settings update indicators
The system SHALL indicate when a newer release is available via a sidebar dot on the Settings link and an update notice banner inside the Settings page linking to the release notes.

#### Scenario: Update banner shown in Settings
- **WHEN** `UpdateAvailable` is true on the Settings page
- **THEN** the page displays the latest release version, a link to the GitHub release notes, and the upgrade instructions

#### Scenario: Up-to-date release hides banner
- **WHEN** `UpdateAvailable` is false on the Settings page
- **THEN** the update notice banner is not rendered

### Requirement: Settings upgrade command uses `stello upgrade` with canonical fallback
The Settings update banner SHALL display `stello upgrade` as the primary copyable command and MAY display a secondary fallback command referencing `https://raw.githubusercontent.com/Dovakiin0/Stello/refs/heads/master/deploy/update.sh` for older installations that predate the `stello upgrade` subcommand.

#### Scenario: Primary upgrade command rendered
- **WHEN** the Settings update banner is rendered for an available update
- **THEN** the primary copyable command is `stello upgrade`

#### Scenario: Fallback script URL is canonical
- **WHEN** the Settings update banner renders the fallback update script command
- **THEN** it uses `https://raw.githubusercontent.com/Dovakiin0/Stello/refs/heads/master/deploy/update.sh` (matching `cmd/stello/cli.go`)
