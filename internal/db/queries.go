package db

import (
	"database/sql"
	"errors"
	"time"
)

var ErrAdminAlreadyExists = errors.New("admin user already exists")

// --- Users & Sessions ---

func (d *DB) UserCount() (int, error) {
	var n int
	err := d.conn.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&n)
	return n, err
}

func (d *DB) CreateUser(username, passwordHash string) (int64, error) {
	res, err := d.conn.Exec(
		`INSERT INTO users (username, password_hash, created_at) VALUES (?, ?, ?)`,
		username, passwordHash, time.Now().UTC(),
	)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// CreateInitialUser atomically creates the single admin account only if no users exist.
func (d *DB) CreateInitialUser(username, passwordHash string) (int64, error) {
	tx, err := d.conn.Begin()
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	var n int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&n); err != nil {
		return 0, err
	}
	if n > 0 {
		return 0, ErrAdminAlreadyExists
	}

	res, err := tx.Exec(
		`INSERT INTO users (username, password_hash, created_at) VALUES (?, ?, ?)`,
		username, passwordHash, time.Now().UTC(),
	)
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return id, nil
}

func (d *DB) GetUserByUsername(username string) (*User, error) {
	u := &User{}
	var totpEnabled int
	err := d.conn.QueryRow(
		`SELECT id, username, password_hash, totp_secret_enc, totp_enabled, created_at FROM users WHERE username = ?`, username,
	).Scan(&u.ID, &u.Username, &u.PasswordHash, &u.TOTPSecretEnc, &totpEnabled, &u.CreatedAt)
	if err != nil {
		return nil, err
	}
	u.TOTPEnabled = totpEnabled != 0
	return u, nil
}

func (d *DB) GetUserByID(id int64) (*User, error) {
	u := &User{}
	var totpEnabled int
	err := d.conn.QueryRow(
		`SELECT id, username, password_hash, totp_secret_enc, totp_enabled, created_at FROM users WHERE id = ?`, id,
	).Scan(&u.ID, &u.Username, &u.PasswordHash, &u.TOTPSecretEnc, &totpEnabled, &u.CreatedAt)
	if err != nil {
		return nil, err
	}
	u.TOTPEnabled = totpEnabled != 0
	return u, nil
}

func (d *DB) UpdateUserPassword(userID int64, passwordHash string) error {
	_, err := d.conn.Exec(`UPDATE users SET password_hash = ? WHERE id = ?`, passwordHash, userID)
	return err
}

func (d *DB) DeleteUserSessions(userID int64) error {
	_, err := d.conn.Exec(`DELETE FROM sessions WHERE user_id = ?`, userID)
	return err
}

func (d *DB) CreateSession(tokenHash string, userID int64, expiresAt time.Time) error {
	_, err := d.conn.Exec(`DELETE FROM sessions WHERE expires_at < ?`, time.Now().UTC())
	if err != nil {
		return err
	}
	_, err = d.conn.Exec(
		`INSERT INTO sessions (token_hash, user_id, expires_at) VALUES (?, ?, ?)`,
		tokenHash, userID, expiresAt.UTC(),
	)
	return err
}

func (d *DB) GetSessionUser(tokenHash string) (*User, error) {
	u := &User{}
	var totpEnabled int
	err := d.conn.QueryRow(`
		SELECT u.id, u.username, u.password_hash, u.totp_secret_enc, u.totp_enabled, u.created_at
		FROM sessions s
		JOIN users u ON u.id = s.user_id
		WHERE s.token_hash = ? AND s.expires_at > ?`,
		tokenHash, time.Now().UTC(),
	).Scan(&u.ID, &u.Username, &u.PasswordHash, &u.TOTPSecretEnc, &totpEnabled, &u.CreatedAt)
	if err != nil {
		return nil, err
	}
	u.TOTPEnabled = totpEnabled != 0
	return u, nil
}

func (d *DB) DeleteSession(tokenHash string) error {
	_, err := d.conn.Exec(`DELETE FROM sessions WHERE token_hash = ?`, tokenHash)
	return err
}

// --- 2FA (TOTP & Recovery Codes) ---

func (d *DB) SetUserTOTP(userID int64, secretEnc string, enabled bool) error {
	en := 0
	if enabled {
		en = 1
	}
	_, err := d.conn.Exec(
		`UPDATE users SET totp_secret_enc = ?, totp_enabled = ? WHERE id = ?`,
		secretEnc, en, userID,
	)
	return err
}

func (d *DB) ReplaceRecoveryCodes(userID int64, codeHashes []string) error {
	tx, err := d.conn.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`DELETE FROM recovery_codes WHERE user_id = ?`, userID); err != nil {
		return err
	}
	now := time.Now().UTC()
	for _, h := range codeHashes {
		if _, err := tx.Exec(
			`INSERT INTO recovery_codes (user_id, code_hash, created_at) VALUES (?, ?, ?)`,
			userID, h, now,
		); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (d *DB) ConsumeRecoveryCode(userID int64, codeHash string) (bool, error) {
	res, err := d.conn.Exec(
		`UPDATE recovery_codes SET used_at = ? WHERE user_id = ? AND code_hash = ? AND used_at IS NULL`,
		time.Now().UTC(), userID, codeHash,
	)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

func (d *DB) RemainingRecoveryCodeCount(userID int64) (int, error) {
	var n int
	err := d.conn.QueryRow(
		`SELECT COUNT(*) FROM recovery_codes WHERE user_id = ? AND used_at IS NULL`,
		userID,
	).Scan(&n)
	return n, err
}

func (d *DB) DeleteRecoveryCodes(userID int64) error {
	_, err := d.conn.Exec(`DELETE FROM recovery_codes WHERE user_id = ?`, userID)
	return err
}

// --- Passkeys (WebAuthn) ---

func (d *DB) CreatePasskey(p *Passkey) (int64, error) {
	be, bs := 0, 0
	if p.BackupEligible {
		be = 1
	}
	if p.BackupState {
		bs = 1
	}
	res, err := d.conn.Exec(`
		INSERT INTO webauthn_credentials
			(user_id, name, credential_id, public_key, attestation_type, aaguid, sign_count, transports, backup_eligible, backup_state, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		p.UserID, p.Name, p.CredentialID, p.PublicKey, p.AttestationType, p.AAGUID, p.SignCount, p.Transports, be, bs, time.Now().UTC(),
	)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (d *DB) ListPasskeysByUser(userID int64) ([]Passkey, error) {
	rows, err := d.conn.Query(`
		SELECT id, user_id, name, credential_id, public_key, attestation_type, aaguid, sign_count, transports, backup_eligible, backup_state, created_at, last_used_at
		FROM webauthn_credentials WHERE user_id = ? ORDER BY created_at DESC`, userID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Passkey
	for rows.Next() {
		var p Passkey
		var be, bs int
		if err := rows.Scan(&p.ID, &p.UserID, &p.Name, &p.CredentialID, &p.PublicKey, &p.AttestationType, &p.AAGUID, &p.SignCount, &p.Transports, &be, &bs, &p.CreatedAt, &p.LastUsedAt); err != nil {
			return nil, err
		}
		p.BackupEligible = be != 0
		p.BackupState = bs != 0
		out = append(out, p)
	}
	return out, rows.Err()
}

func (d *DB) GetPasskeyByCredentialID(credID []byte) (*Passkey, error) {
	var p Passkey
	var be, bs int
	err := d.conn.QueryRow(`
		SELECT id, user_id, name, credential_id, public_key, attestation_type, aaguid, sign_count, transports, backup_eligible, backup_state, created_at, last_used_at
		FROM webauthn_credentials WHERE credential_id = ?`, credID,
	).Scan(&p.ID, &p.UserID, &p.Name, &p.CredentialID, &p.PublicKey, &p.AttestationType, &p.AAGUID, &p.SignCount, &p.Transports, &be, &bs, &p.CreatedAt, &p.LastUsedAt)
	if err != nil {
		return nil, err
	}
	p.BackupEligible = be != 0
	p.BackupState = bs != 0
	return &p, nil
}

func (d *DB) UpdatePasskeyUsage(credID []byte, signCount uint32, backupEligible, backupState bool) error {
	be, bs := 0, 0
	if backupEligible {
		be = 1
	}
	if backupState {
		bs = 1
	}
	_, err := d.conn.Exec(`
		UPDATE webauthn_credentials
		SET sign_count = ?, backup_eligible = ?, backup_state = ?, last_used_at = ?
		WHERE credential_id = ?`,
		signCount, be, bs, time.Now().UTC(), credID,
	)
	return err
}

func (d *DB) DeletePasskey(userID, id int64) error {
	_, err := d.conn.Exec(`DELETE FROM webauthn_credentials WHERE id = ? AND user_id = ?`, id, userID)
	return err
}

// --- Repositories ---

func (d *DB) CreateRepository(r *Repository) (int64, error) {
	res, err := d.conn.Exec(`
		INSERT INTO repositories (name, url, branch, auth_type, auth_secret_enc, webhook_secret_enc, poll_interval_sec, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		r.Name, r.URL, r.Branch, r.AuthType, r.AuthSecretEnc, r.WebhookSecretEnc, r.PollIntervalSec, time.Now().UTC(),
	)
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	r.ID = id
	return id, err
}

func (d *DB) UpdateRepository(r *Repository) error {
	_, err := d.conn.Exec(`
		UPDATE repositories
		SET name = ?, url = ?, branch = ?, auth_type = ?, auth_secret_enc = ?, webhook_secret_enc = ?, poll_interval_sec = ?
		WHERE id = ?`,
		r.Name, r.URL, r.Branch, r.AuthType, r.AuthSecretEnc, r.WebhookSecretEnc, r.PollIntervalSec, r.ID,
	)
	return err
}

func (d *DB) UpdateRepositorySyncState(id int64, sha, msg, lastErr string, polledAt time.Time) error {
	_, err := d.conn.Exec(`
		UPDATE repositories
		SET last_commit_sha = ?, last_commit_msg = ?, last_error = ?, last_polled_at = ?
		WHERE id = ?`,
		sha, msg, lastErr, polledAt.UTC(), id,
	)
	return err
}

func (d *DB) DeleteRepository(id int64) error {
	_, err := d.conn.Exec(`DELETE FROM repositories WHERE id = ?`, id)
	return err
}

func (d *DB) DeleteAllRepositories() error {
	_, err := d.conn.Exec(`DELETE FROM repositories`)
	return err
}

func (d *DB) GetRepository(id int64) (*Repository, error) {
	r := &Repository{}
	var polled sql.NullTime
	err := d.conn.QueryRow(`
		SELECT id, name, url, branch, auth_type, auth_secret_enc, webhook_secret_enc, poll_interval_sec,
		       last_commit_sha, last_commit_msg, last_polled_at, last_error, created_at
		FROM repositories WHERE id = ?`, id,
	).Scan(&r.ID, &r.Name, &r.URL, &r.Branch, &r.AuthType, &r.AuthSecretEnc, &r.WebhookSecretEnc,
		&r.PollIntervalSec, &r.LastCommitSHA, &r.LastCommitMsg, &polled, &r.LastError, &r.CreatedAt)
	if err != nil {
		return nil, err
	}
	if polled.Valid {
		t := polled.Time
		r.LastPolledAt = &t
	}
	return r, nil
}

func (d *DB) GetPrimaryRepository() (*Repository, error) {
	r := &Repository{}
	var polled sql.NullTime
	err := d.conn.QueryRow(`
		SELECT id, name, url, branch, auth_type, auth_secret_enc, webhook_secret_enc, poll_interval_sec,
		       last_commit_sha, last_commit_msg, last_polled_at, last_error, created_at
		FROM repositories ORDER BY id ASC LIMIT 1`,
	).Scan(&r.ID, &r.Name, &r.URL, &r.Branch, &r.AuthType, &r.AuthSecretEnc, &r.WebhookSecretEnc,
		&r.PollIntervalSec, &r.LastCommitSHA, &r.LastCommitMsg, &polled, &r.LastError, &r.CreatedAt)
	if err != nil {
		return nil, err
	}
	if polled.Valid {
		t := polled.Time
		r.LastPolledAt = &t
	}
	return r, nil
}

func (d *DB) ListRepositories() ([]Repository, error) {
	rows, err := d.conn.Query(`
		SELECT id, name, url, branch, auth_type, auth_secret_enc, webhook_secret_enc, poll_interval_sec,
		       last_commit_sha, last_commit_msg, last_polled_at, last_error, created_at
		FROM repositories ORDER BY name ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Repository
	for rows.Next() {
		var r Repository
		var polled sql.NullTime
		if err := rows.Scan(&r.ID, &r.Name, &r.URL, &r.Branch, &r.AuthType, &r.AuthSecretEnc, &r.WebhookSecretEnc,
			&r.PollIntervalSec, &r.LastCommitSHA, &r.LastCommitMsg, &polled, &r.LastError, &r.CreatedAt); err != nil {
			return nil, err
		}
		if polled.Valid {
			t := polled.Time
			r.LastPolledAt = &t
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// --- Projects ---

func (d *DB) CreateProject(p *Project) (int64, error) {
	res, err := d.conn.Exec(`
		INSERT INTO projects (repo_id, name, slug, compose_path, watch_dir, auto_sync, pull_images,
		                      desired_hash, last_deployed_hash, last_deployed_sha, sync_status, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		p.RepoID, p.Name, p.Slug, p.ComposePath, p.WatchDir, boolInt(p.AutoSync), boolInt(p.PullImages),
		p.DesiredHash, p.LastDeployedHash, p.LastDeployedSHA, p.SyncStatus, time.Now().UTC(),
	)
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	p.ID = id
	return id, err
}

func (d *DB) UpdateProject(p *Project) error {
	_, err := d.conn.Exec(`
		UPDATE projects
		SET name = ?, compose_path = ?, watch_dir = ?, auto_sync = ?, pull_images = ?
		WHERE id = ?`,
		p.Name, p.ComposePath, p.WatchDir, boolInt(p.AutoSync), boolInt(p.PullImages), p.ID,
	)
	return err
}

func (d *DB) UpdateProjectSyncState(id int64, desiredHash, deployedHash, deployedSHA, status, lastErr string, syncedAt *time.Time) error {
	_, err := d.conn.Exec(`
		UPDATE projects
		SET desired_hash = ?, last_deployed_hash = ?, last_deployed_sha = ?, sync_status = ?, last_error = ?, last_synced_at = ?
		WHERE id = ?`,
		desiredHash, deployedHash, deployedSHA, status, lastErr, syncedAt, id,
	)
	return err
}

func (d *DB) UpdateProjectDesiredAndStatus(id int64, desiredHash, status string) error {
	_, err := d.conn.Exec(`UPDATE projects SET desired_hash = ?, sync_status = ? WHERE id = ?`, desiredHash, status, id)
	return err
}

func (d *DB) UpdateProjectStatus(id int64, status, lastErr string) error {
	_, err := d.conn.Exec(`UPDATE projects SET sync_status = ?, last_error = ? WHERE id = ?`, status, lastErr, id)
	return err
}

func (d *DB) DeleteProject(id int64) error {
	_, err := d.conn.Exec(`DELETE FROM projects WHERE id = ?`, id)
	return err
}

func (d *DB) GetProject(id int64) (*Project, error) {
	return d.scanProjectRow(d.conn.QueryRow(`
		SELECT p.id, p.repo_id, p.name, p.slug, p.compose_path, p.watch_dir, p.auto_sync, p.pull_images,
		       p.desired_hash, p.last_deployed_hash, p.last_deployed_sha,
		       p.sync_status, p.last_synced_at, p.last_error, p.created_at,
		       r.name, r.branch, (SELECT COUNT(*) FROM secrets s WHERE s.project_id = p.id)
		FROM projects p
		JOIN repositories r ON r.id = p.repo_id
		WHERE p.id = ?`, id))
}

func (d *DB) ListProjects() ([]Project, error) {
	return d.listProjectsQuery(`
		SELECT p.id, p.repo_id, p.name, p.slug, p.compose_path, p.watch_dir, p.auto_sync, p.pull_images,
		       p.desired_hash, p.last_deployed_hash, p.last_deployed_sha,
		       p.sync_status, p.last_synced_at, p.last_error, p.created_at,
		       r.name, r.branch, (SELECT COUNT(*) FROM secrets s WHERE s.project_id = p.id)
		FROM projects p
		JOIN repositories r ON r.id = p.repo_id
		ORDER BY p.name ASC`)
}

func (d *DB) ListProjectsByRepo(repoID int64) ([]Project, error) {
	return d.listProjectsQuery(`
		SELECT p.id, p.repo_id, p.name, p.slug, p.compose_path, p.watch_dir, p.auto_sync, p.pull_images,
		       p.desired_hash, p.last_deployed_hash, p.last_deployed_sha,
		       p.sync_status, p.last_synced_at, p.last_error, p.created_at,
		       r.name, r.branch, (SELECT COUNT(*) FROM secrets s WHERE s.project_id = p.id)
		FROM projects p
		JOIN repositories r ON r.id = p.repo_id
		WHERE p.repo_id = ?
		ORDER BY p.name ASC`, repoID)
}

func (d *DB) listProjectsQuery(query string, args ...any) ([]Project, error) {
	rows, err := d.conn.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Project
	for rows.Next() {
		p, err := d.scanProjectRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *p)
	}
	return out, rows.Err()
}

type rowScanner interface {
	Scan(dest ...any) error
}

func (d *DB) scanProjectRow(sc rowScanner) (*Project, error) {
	var p Project
	var autoInt, pullInt int
	var synced sql.NullTime
	err := sc.Scan(
		&p.ID, &p.RepoID, &p.Name, &p.Slug, &p.ComposePath, &p.WatchDir, &autoInt, &pullInt,
		&p.DesiredHash, &p.LastDeployedHash, &p.LastDeployedSHA,
		&p.SyncStatus, &synced, &p.LastError, &p.CreatedAt,
		&p.RepoName, &p.RepoBranch, &p.SecretCount,
	)
	if err != nil {
		return nil, err
	}
	p.AutoSync = autoInt == 1
	p.PullImages = pullInt == 1
	if synced.Valid {
		t := synced.Time
		p.LastSyncedAt = &t
	}
	return &p, nil
}

// --- Secrets (strictly per-project) ---

func (d *DB) ListSecrets(projectID int64) ([]Secret, error) {
	rows, err := d.conn.Query(`
		SELECT id, project_id, key, value_enc, updated_at
		FROM secrets WHERE project_id = ? ORDER BY key ASC`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Secret
	for rows.Next() {
		var s Secret
		if err := rows.Scan(&s.ID, &s.ProjectID, &s.Key, &s.ValueEnc, &s.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func (d *DB) GetSecret(projectID, secretID int64) (*Secret, error) {
	var s Secret
	err := d.conn.QueryRow(`
		SELECT id, project_id, key, value_enc, updated_at
		FROM secrets WHERE id = ? AND project_id = ?`, secretID, projectID,
	).Scan(&s.ID, &s.ProjectID, &s.Key, &s.ValueEnc, &s.UpdatedAt)
	if err != nil {
		return nil, err
	}
	return &s, nil
}

func (d *DB) UpsertSecret(projectID int64, key, valueEnc string) error {
	_, err := d.conn.Exec(`
		INSERT INTO secrets (project_id, key, value_enc, updated_at)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(project_id, key) DO UPDATE SET value_enc = excluded.value_enc, updated_at = excluded.updated_at`,
		projectID, key, valueEnc, time.Now().UTC(),
	)
	return err
}

func (d *DB) UpsertSecretsBulk(projectID int64, items []Secret) error {
	tx, err := d.conn.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	now := time.Now().UTC()
	stmt, err := tx.Prepare(`
		INSERT INTO secrets (project_id, key, value_enc, updated_at)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(project_id, key) DO UPDATE SET value_enc = excluded.value_enc, updated_at = excluded.updated_at`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	for _, item := range items {
		if _, err := stmt.Exec(projectID, item.Key, item.ValueEnc, now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (d *DB) DeleteSecret(projectID, secretID int64) error {
	_, err := d.conn.Exec(`DELETE FROM secrets WHERE id = ? AND project_id = ?`, secretID, projectID)
	return err
}

func (d *DB) ReplaceSecrets(projectID int64, items []Secret) error {
	tx, err := d.conn.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.Exec(`DELETE FROM secrets WHERE project_id = ?`, projectID); err != nil {
		return err
	}
	if len(items) > 0 {
		now := time.Now().UTC()
		stmt, err := tx.Prepare(`INSERT INTO secrets (project_id, key, value_enc, updated_at) VALUES (?, ?, ?, ?)`)
		if err != nil {
			return err
		}
		defer stmt.Close()
		for _, item := range items {
			if _, err := stmt.Exec(projectID, item.Key, item.ValueEnc, now); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

// --- Deployments ---

const MaxDeploymentsPerProject = 10

func (d *DB) CreateDeployment(dep *Deployment) (int64, error) {
	res, err := d.conn.Exec(`
		INSERT INTO deployments (project_id, trigger_type, trigger_detail, commit_sha, status, log_output, started_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		dep.ProjectID, dep.TriggerType, dep.TriggerDetail, dep.CommitSHA, dep.Status, dep.LogOutput, dep.StartedAt.UTC(),
	)
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	dep.ID = id
	return id, err
}

func (d *DB) FinishDeployment(id, projectID int64, status, logOutput string, finishedAt time.Time) error {
	if _, err := d.conn.Exec(`
		UPDATE deployments SET status = ?, log_output = ?, finished_at = ? WHERE id = ?`,
		status, logOutput, finishedAt.UTC(), id,
	); err != nil {
		return err
	}
	// Keep only the most recent deployments per project to keep SQLite small.
	_, err := d.conn.Exec(`
		DELETE FROM deployments
		WHERE project_id = ? AND id NOT IN (
			SELECT id FROM deployments WHERE project_id = ? ORDER BY id DESC LIMIT ?
		)`, projectID, projectID, MaxDeploymentsPerProject)
	return err
}

func (d *DB) PruneOldDeployments(keep int) error {
	if keep <= 0 {
		keep = MaxDeploymentsPerProject
	}
	_, err := d.conn.Exec(`
		DELETE FROM deployments
		WHERE id NOT IN (
			SELECT id FROM (
				SELECT id, ROW_NUMBER() OVER (PARTITION BY project_id ORDER BY id DESC) AS rn
				FROM deployments
			) WHERE rn <= ?
		)`, keep)
	return err
}

func (d *DB) GetDeployment(id int64) (*Deployment, error) {
	var dep Deployment
	var finished sql.NullTime
	err := d.conn.QueryRow(`
		SELECT id, project_id, trigger_type, trigger_detail, commit_sha, status, log_output, started_at, finished_at
		FROM deployments WHERE id = ?`, id,
	).Scan(&dep.ID, &dep.ProjectID, &dep.TriggerType, &dep.TriggerDetail, &dep.CommitSHA,
		&dep.Status, &dep.LogOutput, &dep.StartedAt, &finished)
	if err != nil {
		return nil, err
	}
	if finished.Valid {
		t := finished.Time
		dep.FinishedAt = &t
	}
	return &dep, nil
}

func (d *DB) ListDeployments(projectID int64, limit int) ([]Deployment, error) {
	if limit <= 0 {
		limit = MaxDeploymentsPerProject
	}
	rows, err := d.conn.Query(`
		SELECT id, project_id, trigger_type, trigger_detail, commit_sha, status, log_output, started_at, finished_at
		FROM deployments WHERE project_id = ? ORDER BY id DESC LIMIT ?`, projectID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Deployment
	for rows.Next() {
		var dep Deployment
		var finished sql.NullTime
		if err := rows.Scan(&dep.ID, &dep.ProjectID, &dep.TriggerType, &dep.TriggerDetail, &dep.CommitSHA,
			&dep.Status, &dep.LogOutput, &dep.StartedAt, &finished); err != nil {
			return nil, err
		}
		if finished.Valid {
			t := finished.Time
			dep.FinishedAt = &t
		}
		out = append(out, dep)
	}
	return out, rows.Err()
}

// --- Notification Channels ---

func (d *DB) CreateNotificationChannel(ch *NotificationChannel) (int64, error) {
	res, err := d.conn.Exec(`
		INSERT INTO notification_channels (name, type, config_enc, events, enabled, created_at)
		VALUES (?, ?, ?, ?, ?, ?)`,
		ch.Name, ch.Type, ch.ConfigEnc, ch.Events, boolInt(ch.Enabled), time.Now().UTC(),
	)
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	ch.ID = id
	return id, err
}

func (d *DB) GetNotificationChannel(id int64) (*NotificationChannel, error) {
	var ch NotificationChannel
	var enabled int
	err := d.conn.QueryRow(`
		SELECT id, name, type, config_enc, events, enabled, created_at
		FROM notification_channels WHERE id = ?`, id,
	).Scan(&ch.ID, &ch.Name, &ch.Type, &ch.ConfigEnc, &ch.Events, &enabled, &ch.CreatedAt)
	if err != nil {
		return nil, err
	}
	ch.Enabled = enabled == 1
	return &ch, nil
}

func (d *DB) ListNotificationChannels() ([]NotificationChannel, error) {
	rows, err := d.conn.Query(`
		SELECT id, name, type, config_enc, events, enabled, created_at
		FROM notification_channels ORDER BY id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []NotificationChannel
	for rows.Next() {
		var ch NotificationChannel
		var enabled int
		if err := rows.Scan(&ch.ID, &ch.Name, &ch.Type, &ch.ConfigEnc, &ch.Events, &enabled, &ch.CreatedAt); err != nil {
			return nil, err
		}
		ch.Enabled = enabled == 1
		out = append(out, ch)
	}
	return out, rows.Err()
}

func (d *DB) ToggleNotificationChannel(id int64) error {
	_, err := d.conn.Exec(`UPDATE notification_channels SET enabled = 1 - enabled WHERE id = ?`, id)
	return err
}

func (d *DB) DeleteNotificationChannel(id int64) error {
	_, err := d.conn.Exec(`DELETE FROM notification_channels WHERE id = ?`, id)
	return err
}

// --- Registries ---

func (d *DB) UpsertRegistry(server, username, passwordEnc string) error {
	_, err := d.conn.Exec(`
		INSERT INTO registries (server, username, password_enc, created_at)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(server) DO UPDATE SET username = excluded.username, password_enc = excluded.password_enc`,
		server, username, passwordEnc, time.Now().UTC(),
	)
	return err
}

func (d *DB) ListRegistries() ([]Registry, error) {
	rows, err := d.conn.Query(`SELECT id, server, username, password_enc, created_at FROM registries ORDER BY server ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Registry
	for rows.Next() {
		var r Registry
		if err := rows.Scan(&r.ID, &r.Server, &r.Username, &r.PasswordEnc, &r.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (d *DB) DeleteRegistry(id int64) error {
	_, err := d.conn.Exec(`DELETE FROM registries WHERE id = ?`, id)
	return err
}

// --- Ingress & Routes ---

func (d *DB) GetIngressConfig() (*IngressConfig, error) {
	var cfg IngressConfig
	var enabled int
	err := d.conn.QueryRow(`
		SELECT enabled, dashboard_domain, acme_email, custom_global, custom_raw, updated_at
		FROM ingress_config WHERE id = 1`,
	).Scan(&enabled, &cfg.DashboardDomain, &cfg.ACMEEmail, &cfg.CustomGlobal, &cfg.CustomRaw, &cfg.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return &IngressConfig{}, nil
	}
	if err != nil {
		return nil, err
	}
	cfg.Enabled = enabled == 1
	return &cfg, nil
}

func (d *DB) SaveIngressConfig(cfg *IngressConfig) error {
	now := time.Now().UTC()
	_, err := d.conn.Exec(`
		INSERT INTO ingress_config (id, enabled, dashboard_domain, acme_email, custom_global, custom_raw, updated_at)
		VALUES (1, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			enabled = excluded.enabled,
			dashboard_domain = excluded.dashboard_domain,
			acme_email = excluded.acme_email,
			custom_global = excluded.custom_global,
			custom_raw = excluded.custom_raw,
			updated_at = excluded.updated_at`,
		boolInt(cfg.Enabled), cfg.DashboardDomain, cfg.ACMEEmail, cfg.CustomGlobal, cfg.CustomRaw, now,
	)
	if err == nil {
		cfg.UpdatedAt = now
	}
	return err
}

func (d *DB) CreateBaseDomain(b *BaseDomain) (int64, error) {
	now := time.Now().UTC()
	res, err := d.conn.Exec(`
		INSERT INTO base_domains (domain, provider, cf_api_token_enc, cf_zone_id, target_ip, proxied, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		b.Domain, b.Provider, b.CFAPITokenEnc, b.CFZoneID, b.TargetIP, boolInt(b.Proxied), now,
	)
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	b.ID = id
	b.CreatedAt = now
	return id, err
}

func (d *DB) GetBaseDomain(id int64) (*BaseDomain, error) {
	var b BaseDomain
	var proxied int
	err := d.conn.QueryRow(`
		SELECT id, domain, provider, cf_api_token_enc, cf_zone_id, target_ip, proxied, created_at
		FROM base_domains WHERE id = ?`, id,
	).Scan(&b.ID, &b.Domain, &b.Provider, &b.CFAPITokenEnc, &b.CFZoneID, &b.TargetIP, &proxied, &b.CreatedAt)
	if err != nil {
		return nil, err
	}
	b.Proxied = proxied == 1
	return &b, nil
}

func (d *DB) ListBaseDomains() ([]BaseDomain, error) {
	rows, err := d.conn.Query(`
		SELECT id, domain, provider, cf_api_token_enc, cf_zone_id, target_ip, proxied, created_at
		FROM base_domains ORDER BY domain ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []BaseDomain
	for rows.Next() {
		var b BaseDomain
		var proxied int
		if err := rows.Scan(&b.ID, &b.Domain, &b.Provider, &b.CFAPITokenEnc, &b.CFZoneID, &b.TargetIP, &proxied, &b.CreatedAt); err != nil {
			return nil, err
		}
		b.Proxied = proxied == 1
		out = append(out, b)
	}
	return out, rows.Err()
}

func (d *DB) DeleteBaseDomain(id int64) error {
	_, err := d.conn.Exec(`DELETE FROM base_domains WHERE id = ?`, id)
	return err
}

func (d *DB) CreateRoute(r *Route) (int64, error) {
	now := time.Now().UTC()
	res, err := d.conn.Exec(`
		INSERT INTO routes (project_id, domain, service_name, target_port, custom_directives, base_domain_id, cf_zone_id, cf_record_id, cf_proxied, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.ProjectID, r.Domain, r.ServiceName, r.TargetPort, r.CustomDirectives, r.BaseDomainID, r.CFZoneID, r.CFRecordID, boolInt(r.CFProxied), now, now,
	)
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	r.ID = id
	r.CreatedAt = now
	r.UpdatedAt = now
	return id, err
}

func (d *DB) UpdateRoute(r *Route) error {
	now := time.Now().UTC()
	_, err := d.conn.Exec(`
		UPDATE routes
		SET domain = ?, service_name = ?, target_port = ?, custom_directives = ?, cf_record_id = ?, cf_proxied = ?, updated_at = ?
		WHERE id = ? AND project_id = ?`,
		r.Domain, r.ServiceName, r.TargetPort, r.CustomDirectives, r.CFRecordID, boolInt(r.CFProxied), now, r.ID, r.ProjectID,
	)
	if err == nil {
		r.UpdatedAt = now
	}
	return err
}

func (d *DB) GetRoute(id int64) (*Route, error) {
	var r Route
	var cfProxied int
	err := d.conn.QueryRow(`
		SELECT rt.id, rt.project_id, rt.domain, rt.service_name, rt.target_port, rt.custom_directives,
		       rt.base_domain_id, rt.cf_zone_id, rt.cf_record_id, rt.cf_proxied, rt.created_at, rt.updated_at,
		       p.slug, p.name
		FROM routes rt
		JOIN projects p ON p.id = rt.project_id
		WHERE rt.id = ?`, id,
	).Scan(&r.ID, &r.ProjectID, &r.Domain, &r.ServiceName, &r.TargetPort, &r.CustomDirectives,
		&r.BaseDomainID, &r.CFZoneID, &r.CFRecordID, &cfProxied, &r.CreatedAt, &r.UpdatedAt, &r.ProjectSlug, &r.ProjectName)
	if err != nil {
		return nil, err
	}
	r.CFProxied = cfProxied == 1
	return &r, nil
}

func (d *DB) DeleteRoute(projectID, routeID int64) error {
	_, err := d.conn.Exec(`DELETE FROM routes WHERE id = ? AND project_id = ?`, routeID, projectID)
	return err
}

func (d *DB) ListRoutesByProject(projectID int64) ([]Route, error) {
	return d.listRoutesQuery(`
		SELECT rt.id, rt.project_id, rt.domain, rt.service_name, rt.target_port, rt.custom_directives,
		       rt.base_domain_id, rt.cf_zone_id, rt.cf_record_id, rt.cf_proxied, rt.created_at, rt.updated_at,
		       p.slug, p.name
		FROM routes rt
		JOIN projects p ON p.id = rt.project_id
		WHERE rt.project_id = ?
		ORDER BY rt.domain ASC`, projectID)
}

func (d *DB) ListAllRoutes() ([]Route, error) {
	return d.listRoutesQuery(`
		SELECT rt.id, rt.project_id, rt.domain, rt.service_name, rt.target_port, rt.custom_directives,
		       rt.base_domain_id, rt.cf_zone_id, rt.cf_record_id, rt.cf_proxied, rt.created_at, rt.updated_at,
		       p.slug, p.name
		FROM routes rt
		JOIN projects p ON p.id = rt.project_id
		ORDER BY rt.domain ASC`)
}

func (d *DB) listRoutesQuery(q string, args ...any) ([]Route, error) {
	rows, err := d.conn.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Route
	for rows.Next() {
		var r Route
		var cfProxied int
		if err := rows.Scan(&r.ID, &r.ProjectID, &r.Domain, &r.ServiceName, &r.TargetPort, &r.CustomDirectives,
			&r.BaseDomainID, &r.CFZoneID, &r.CFRecordID, &cfProxied, &r.CreatedAt, &r.UpdatedAt, &r.ProjectSlug, &r.ProjectName); err != nil {
			return nil, err
		}
		r.CFProxied = cfProxied == 1
		out = append(out, r)
	}
	return out, rows.Err()
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
