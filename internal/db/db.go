package db

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"

	_ "modernc.org/sqlite"
)

type DB struct {
	conn *sql.DB
}

func Open(dataDir string) (*DB, error) {
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, err
	}
	_ = os.Chmod(dataDir, 0o700)
	dbPath := filepath.Join(dataDir, "stello.db")
	conn, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, err
	}
	// Single connection avoids SQLITE_BUSY across polling + HTTP requests.
	conn.SetMaxOpenConns(1)

	pragmas := []string{
		"PRAGMA journal_mode=WAL;",
		"PRAGMA busy_timeout=5000;",
		"PRAGMA foreign_keys=ON;",
	}
	for _, p := range pragmas {
		if _, err := conn.Exec(p); err != nil {
			_ = conn.Close()
			return nil, err
		}
	}

	d := &DB{conn: conn}
	if err := d.migrate(); err != nil {
		_ = conn.Close()
		return nil, err
	}
	_ = d.PruneOldDeployments(MaxDeploymentsPerProject)
	return d, nil
}

func (d *DB) Close() error {
	return d.conn.Close()
}

func (d *DB) migrate() error {
	schema := `
CREATE TABLE IF NOT EXISTS users (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	username TEXT UNIQUE NOT NULL,
	password_hash TEXT NOT NULL,
	created_at DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS sessions (
	token_hash TEXT PRIMARY KEY,
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	expires_at DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS repositories (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	name TEXT UNIQUE NOT NULL,
	url TEXT NOT NULL,
	branch TEXT NOT NULL DEFAULT 'main',
	auth_type TEXT NOT NULL DEFAULT 'none',
	auth_secret_enc TEXT NOT NULL DEFAULT '',
	webhook_secret_enc TEXT NOT NULL DEFAULT '',
	poll_interval_sec INTEGER NOT NULL DEFAULT 60,
	last_commit_sha TEXT NOT NULL DEFAULT '',
	last_commit_msg TEXT NOT NULL DEFAULT '',
	last_polled_at DATETIME,
	last_error TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS projects (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	repo_id INTEGER NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
	name TEXT NOT NULL,
	slug TEXT UNIQUE NOT NULL,
	compose_path TEXT NOT NULL,
	watch_dir TEXT NOT NULL DEFAULT '',
	auto_sync INTEGER NOT NULL DEFAULT 1,
	pull_images INTEGER NOT NULL DEFAULT 1,
	desired_hash TEXT NOT NULL DEFAULT '',
	last_deployed_hash TEXT NOT NULL DEFAULT '',
	last_deployed_sha TEXT NOT NULL DEFAULT '',
	sync_status TEXT NOT NULL DEFAULT 'out_of_sync',
	last_synced_at DATETIME,
	last_error TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS secrets (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	project_id INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
	key TEXT NOT NULL,
	value_enc TEXT NOT NULL,
	updated_at DATETIME NOT NULL,
	UNIQUE(project_id, key)
);

CREATE TABLE IF NOT EXISTS deployments (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	project_id INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
	trigger_type TEXT NOT NULL,
	trigger_detail TEXT NOT NULL DEFAULT '',
	commit_sha TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL,
	log_output TEXT NOT NULL DEFAULT '',
	started_at DATETIME NOT NULL,
	finished_at DATETIME
);

CREATE TABLE IF NOT EXISTS notification_channels (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	name TEXT NOT NULL,
	type TEXT NOT NULL,
	config_enc TEXT NOT NULL,
	events TEXT NOT NULL DEFAULT 'deploy_succeeded,deploy_failed',
	enabled INTEGER NOT NULL DEFAULT 1,
	created_at DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS registries (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	server TEXT UNIQUE NOT NULL,
	username TEXT NOT NULL,
	password_enc TEXT NOT NULL,
	created_at DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS ingress_config (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	enabled INTEGER NOT NULL DEFAULT 0,
	dashboard_domain TEXT NOT NULL DEFAULT '',
	acme_email TEXT NOT NULL DEFAULT '',
	custom_global TEXT NOT NULL DEFAULT '',
	custom_raw TEXT NOT NULL DEFAULT '',
	updated_at DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS routes (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	project_id INTEGER NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
	domain TEXT UNIQUE NOT NULL,
	service_name TEXT NOT NULL,
	target_port INTEGER NOT NULL,
	custom_directives TEXT NOT NULL DEFAULT '',
	base_domain_id INTEGER NOT NULL DEFAULT 0,
	cf_zone_id TEXT NOT NULL DEFAULT '',
	cf_record_id TEXT NOT NULL DEFAULT '',
	cf_proxied INTEGER NOT NULL DEFAULT 0,
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS base_domains (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	domain TEXT UNIQUE NOT NULL,
	provider TEXT NOT NULL DEFAULT 'manual',
	cf_api_token_enc TEXT NOT NULL DEFAULT '',
	cf_zone_id TEXT NOT NULL DEFAULT '',
	target_ip TEXT NOT NULL DEFAULT '',
	proxied INTEGER NOT NULL DEFAULT 0,
	created_at DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS recovery_codes (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	code_hash TEXT NOT NULL,
	used_at DATETIME,
	created_at DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS webauthn_credentials (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	name TEXT NOT NULL,
	credential_id BLOB UNIQUE NOT NULL,
	public_key BLOB NOT NULL,
	attestation_type TEXT NOT NULL DEFAULT '',
	aaguid BLOB,
	sign_count INTEGER NOT NULL DEFAULT 0,
	transports TEXT NOT NULL DEFAULT '',
	backup_eligible INTEGER NOT NULL DEFAULT 0,
	backup_state INTEGER NOT NULL DEFAULT 0,
	created_at DATETIME NOT NULL,
	last_used_at DATETIME
);
`
	if _, err := d.conn.Exec(schema); err != nil {
		return err
	}
	for _, colSQL := range []string{
		`ALTER TABLE routes ADD COLUMN base_domain_id INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE routes ADD COLUMN cf_zone_id TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE routes ADD COLUMN cf_record_id TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE routes ADD COLUMN cf_proxied INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE users ADD COLUMN totp_secret_enc TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE users ADD COLUMN totp_enabled INTEGER NOT NULL DEFAULT 0`,
	} {
		if _, err := d.conn.Exec(colSQL); err != nil && !strings.Contains(strings.ToLower(err.Error()), "duplicate column") {
			return err
		}
	}
	return nil
}
