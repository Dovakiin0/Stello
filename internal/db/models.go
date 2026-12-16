package db

import "time"

type User struct {
	ID            int64
	Username      string
	PasswordHash  string
	TOTPSecretEnc string
	TOTPEnabled   bool
	CreatedAt     time.Time
}

type Passkey struct {
	ID              int64
	UserID          int64
	Name            string
	CredentialID    []byte
	PublicKey       []byte
	AttestationType string
	AAGUID          []byte
	SignCount       uint32
	Transports      string
	BackupEligible  bool
	BackupState     bool
	CreatedAt       time.Time
	LastUsedAt      *time.Time
}

type Session struct {
	TokenHash string
	UserID    int64
	ExpiresAt time.Time
}

type Repository struct {
	ID               int64
	Name             string
	URL              string
	Branch           string
	AuthType         string // none | token | ssh
	AuthSecretEnc    string
	WebhookSecretEnc string
	PollIntervalSec  int
	LastCommitSHA    string
	LastCommitMsg    string
	LastPolledAt     *time.Time
	LastError        string
	CreatedAt        time.Time
}

type Project struct {
	ID               int64
	RepoID           int64
	Name             string
	Slug             string
	ComposePath      string
	WatchDir         string
	AutoSync         bool
	PullImages       bool
	DesiredHash      string
	LastDeployedHash string
	LastDeployedSHA  string
	SyncStatus       string // synced | out_of_sync | syncing | failed
	LastSyncedAt     *time.Time
	LastError        string
	CreatedAt        time.Time

	// Joined/computed fields for display
	RepoName    string
	RepoBranch  string
	SecretCount int
}

type Secret struct {
	ID        int64
	ProjectID int64
	Key       string
	ValueEnc  string
	UpdatedAt time.Time
}

type Deployment struct {
	ID            int64
	ProjectID     int64
	TriggerType   string // git_webhook | git_poll | secret_changed | manual
	TriggerDetail string
	CommitSHA     string
	Status        string // running | succeeded | failed
	LogOutput     string
	StartedAt     time.Time
	FinishedAt    *time.Time
}

type NotificationChannel struct {
	ID        int64
	Name      string
	Type      string // discord | telegram | email
	ConfigEnc string
	Events    string // comma-separated: deploy_succeeded,deploy_failed,drift_detected
	Enabled   bool
	CreatedAt time.Time
}

type Registry struct {
	ID          int64
	Server      string
	Username    string
	PasswordEnc string
	CreatedAt   time.Time
}

type IngressConfig struct {
	Enabled         bool
	DashboardDomain string
	ACMEEmail       string
	CustomGlobal    string
	CustomRaw       string
	UpdatedAt       time.Time
}

type BaseDomain struct {
	ID            int64
	Domain        string
	Provider      string // manual | cloudflare
	CFAPITokenEnc string
	CFZoneID      string
	TargetIP      string
	Proxied       bool
	CreatedAt     time.Time
}

type Route struct {
	ID               int64
	ProjectID        int64
	Domain           string
	ServiceName      string
	TargetPort       int
	CustomDirectives string
	BaseDomainID     int64
	CFZoneID         string
	CFRecordID       string
	CFProxied        bool
	CreatedAt        time.Time
	UpdatedAt        time.Time

	ProjectSlug string
	ProjectName string
}
