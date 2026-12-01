package config

import (
	"errors"
	"fmt"
	"github.com/fleetdeck/fleetdeck/internal/fleet"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"
)

type Config struct {
	Fleet      fleet.Config     `toml:"fleet"`
	Server     ServerConfig     `toml:"server"`
	Traefik    TraefikConfig    `toml:"traefik"`
	GitHub     GitHubConfig     `toml:"github"`
	Defaults   DefaultsConfig   `toml:"defaults"`
	Backup     BackupConfig     `toml:"backup"`
	Discovery  DiscoveryConfig  `toml:"discovery"`
	Audit      AuditConfig      `toml:"audit"`
	Monitoring MonitoringConfig `toml:"monitoring"`
	DNS        DNSConfig        `toml:"dns"`
	Deploy     DeployConfig     `toml:"deploy"`
	Release    ReleaseConfig    `toml:"release"`
}

type AuditConfig struct {
	Journal bool   `toml:"journal"`
	Enabled bool   `toml:"enabled"`
	LogPath string `toml:"log_path"`
}

type ServerConfig struct {
	BasePath      string     `toml:"base_path"`
	Domain        string     `toml:"domain"`
	EncryptionKey string     `toml:"encryption_key"`
	APIToken      string     `toml:"api_token"`
	MetricsToken  string     `toml:"metrics_token"`
	OIDC          OIDCConfig `toml:"oidc"`
	WebhookSecret string     `toml:"webhook_secret"`

	// MaxConcurrentDeploys caps how many deploys the HTTP server will
	// run in parallel (webhook-triggered or dashboard-triggered). Zero
	// means "use the default" (3) — intentionally modest so a 2-4 GB
	// VPS doesn't page out under a coordinated 20-repo push.
	MaxConcurrentDeploys int `toml:"max_concurrent_deploys"`
}

// OIDCConfig contains deployment settings, never a private signing key.
type OIDCConfig struct {
	Enabled          bool   `toml:"enabled"`
	Issuer           string `toml:"issuer"`
	ClientID         string `toml:"client_id"`
	ClientSecretFile string `toml:"client_secret_file"`
	PublicURL        string `toml:"public_url"`
	AdminGroup       string `toml:"admin_group"`
	// Empty means webauthn. hardware additionally requires Authelia's hwk claim.
	AuthenticationMethod string `toml:"authentication_method"`
}

type TraefikConfig struct {
	Network      string `toml:"network"`
	Entrypoint   string `toml:"entrypoint"`
	CertResolver string `toml:"cert_resolver"`
}

type GitHubConfig struct {
	DefaultOrg string `toml:"default_org"`
}

type DefaultsConfig struct {
	Template        string `toml:"template"`
	PostgresVersion string `toml:"postgres_version"`
}

type BackupConfig struct {
	BasePath         string             `toml:"base_path"`
	MaxManualBackups int                `toml:"max_manual_backups"`
	MaxSnapshots     int                `toml:"max_snapshots"`
	MaxAgeDays       int                `toml:"max_age_days"`
	MaxTotalSizeGB   int                `toml:"max_total_size_gb"`
	AutoSnapshot     bool               `toml:"auto_snapshot"`
	Remote           BackupRemoteConfig `toml:"remote"`
}

// BackupRemoteConfig describes an off-server destination where completed
// backups should be mirrored. Local backups remain the source of truth;
// the remote is a disaster-recovery copy in case the server is lost.
type BackupRemoteConfig struct {
	// Driver picks the upload backend:
	//   ""       — no remote configured (default, local-only).
	//   "rclone" — shells out to `rclone`, which supports S3, B2, GCS,
	//              SFTP, WebDAV, and ~50 other backends via rclone's own
	//              config. See `man rclone config`.
	Driver string `toml:"driver"`

	// Target is the destination passed to the driver. For rclone this is
	// the `<remote>:<path>` form, e.g. "b2:my-fleet-backups" or
	// "r2:backups/production".
	Target string `toml:"target"`

	// AutoPush controls whether `fleetdeck backup create` pushes the new
	// backup to the remote synchronously before returning. Disabled by
	// default so a slow remote never extends deploy duration unexpectedly.
	AutoPush bool `toml:"auto_push"`
}

type DiscoveryConfig struct {
	SearchPaths  []string `toml:"search_paths"`
	ExcludePaths []string `toml:"exclude_paths"`
}

type MonitoringConfig struct {
	StateFile          string   `toml:"state_file"`
	TelegramConfigFile string   `toml:"telegram_config_file"`
	SMTPConfigFile     string   `toml:"smtp_config_file"`
	EmailTo            []string `toml:"email_to"`
	Enabled            bool     `toml:"enabled"`
	Interval           string   `toml:"interval"`
	Timeout            string   `toml:"timeout"`
	WebhookURL         string   `toml:"webhook_url"`
	SlackURL           string   `toml:"slack_url"`
	Threshold          int      `toml:"failure_threshold"`
}

type DNSConfig struct {
	Provider string `toml:"provider"`
	APIToken string `toml:"api_token"`
}

type DeployConfig struct {
	Strategy       string `toml:"strategy"`
	DefaultProfile string `toml:"default_profile"`
	Timeout        string `toml:"timeout"`
}

// ReleaseConfig is an operator-owned allowlist for bounded release jobs. Job
// requests can select one of these IDs but cannot provide paths, commands or
// health URLs themselves. Production remains independently disabled until an
// operator explicitly enables it after validating their backup provider.
type ReleaseConfig struct {
	Enabled                 bool                           `toml:"enabled"`
	AllowProduction         bool                           `toml:"allow_production"`
	ProductionBackupCommand string                         `toml:"production_backup_command"`
	Targets                 map[string]ReleaseTargetConfig `toml:"targets"`
}

type ReleaseTargetConfig struct {
	Maintenance *ReleaseMaintenanceConfig `toml:"maintenance"`
	// CI receive requires an exact component-to-registry repository allowlist.
	ImageRepositories   map[string]string `toml:"image_repositories"`
	Project             string            `toml:"project"`
	Environment         string            `toml:"environment"`
	Profile             string            `toml:"profile"`
	ComposeFile         string            `toml:"compose_file"`
	MigrationService    string            `toml:"migration_service"`
	MigrationArgs       []string          `toml:"migration_args"`
	HealthProfile       string            `toml:"health_profile"`
	HealthURLs          []string          `toml:"health_urls"`
	HealthMaxAttempts   int               `toml:"health_max_attempts"`
	HealthRetryInterval string            `toml:"health_retry_interval"`
	HealthTimeout       string            `toml:"health_timeout"`
}

// Per-target opt-in. The original staging protocol never accepts a qualification.
type MaintenanceQualification struct {
	SingleOperatorReleaseID      string `toml:"single_operator_release_id"`
	SingleOperatorManifestDigest string `toml:"single_operator_manifest_digest"`
	SingleOperatorValidUntil     string `toml:"single_operator_valid_until"`
	AllowInventoryEnrollment     bool   `toml:"allow_inventory_enrollment"`
	ProductionTargetID           string `toml:"production_target_id"`
	StagingTargetID              string `toml:"staging_target_id"`
}

type ReleaseMaintenanceConfig struct {
	Qualification   *MaintenanceQualification `toml:"qualification"`
	GuardCommand    string                    `toml:"guard_command"`
	BackupCommand   string                    `toml:"backup_command"`
	DatabaseService string                    `toml:"database_service"`
	MigratorService string                    `toml:"migrator_service"`
	WriterServices  []string                  `toml:"writer_services"`
}

func (t ReleaseTargetConfig) ValidateMaintenance() error {
	m := t.Maintenance
	if m != nil && m.Qualification != nil {
		if err := t.validateQualification(); err != nil {
			return err
		}
	} else if t.Environment != "staging" {
		return fmt.Errorf("unqualified maintenance is staging only")
	}
	if m == nil || len(t.ImageRepositories) == 0 ||
		!filepath.IsAbs(m.GuardCommand) || !filepath.IsAbs(m.BackupCommand) ||
		m.GuardCommand == m.BackupCommand || !releaseIdentifierPattern.MatchString(m.DatabaseService) ||
		len(m.WriterServices) == 0 || len(m.WriterServices) > 32 || t.MigrationService == "" || len(t.MigrationArgs) == 0 {
		return fmt.Errorf("maintenance requires an enrolled target, dedicated providers, database and writers")
	}
	if _, exists := t.ImageRepositories[m.DatabaseService]; exists {
		return fmt.Errorf("the maintenance database cannot be a deployment component")
	}
	if !releaseIdentifierPattern.MatchString(m.MigratorService) || m.MigratorService == m.DatabaseService {
		return fmt.Errorf("maintenance requires a dedicated one-shot migration service")
	}
	if _, exists := t.ImageRepositories[m.MigratorService]; exists {
		return fmt.Errorf("maintenance migrator cannot be started as an application component")
	}
	seen := map[string]bool{}
	for _, s := range m.WriterServices {
		if !releaseIdentifierPattern.MatchString(s) || seen[s] || s == m.DatabaseService || t.ImageRepositories[s] == "" {
			return fmt.Errorf("invalid or unpinned maintenance writer")
		}
		seen[s] = true
	}
	if !seen[t.MigrationService] {
		return fmt.Errorf("migration service must be a pinned maintenance writer")
	}
	return nil
}

// SingleOperatorDeadline returns the fixed UTC end of the enrolled release window.
func (q MaintenanceQualification) SingleOperatorDeadline() (time.Time, error) {
	deadline, err := time.Parse(time.RFC3339, q.SingleOperatorValidUntil)
	if err != nil || !strings.HasSuffix(q.SingleOperatorValidUntil, "Z") {
		return time.Time{}, errors.New("single-operator deadline requires an explicit RFC3339 UTC time ending in Z")
	}
	return deadline, nil
}

func (t ReleaseTargetConfig) validateQualification() error {
	q := t.Maintenance.Qualification
	if q.SingleOperatorReleaseID != "" || q.SingleOperatorManifestDigest != "" || q.SingleOperatorValidUntil != "" {
		if _, err := q.SingleOperatorDeadline(); err != nil || !releaseIdentifierPattern.MatchString(q.SingleOperatorReleaseID) || !releaseDigestPattern.MatchString(q.SingleOperatorManifestDigest) {
			return errors.New("single-operator policy requires one exact release, manifest digest and UTC deadline")
		}
	}
	if q.AllowInventoryEnrollment && t.Environment != "production" {
		return fmt.Errorf("existing inventory enrollment requires a production target")
	}
	if !releaseIdentifierPattern.MatchString(q.ProductionTargetID) || !releaseIdentifierPattern.MatchString(q.StagingTargetID) ||
		q.ProductionTargetID == q.StagingTargetID ||
		!(t.Environment == "production" && t.Project == q.ProductionTargetID || t.Environment == "staging" && t.Project == q.StagingTargetID) {
		return fmt.Errorf("qualification must bind a distinct named production and staging project")
	}
	if t.Profile != "standard-core" || t.HealthProfile != t.Profile || t.MigrationService != "api" ||
		len(t.ImageRepositories) != 3 || len(t.HealthURLs) != 3 {
		return fmt.Errorf("qualified target requires the standard-core deployment and health profiles")
	}
	seenRepo := map[string]bool{}
	for _, name := range []string{"api", "web", "core"} {
		repo := t.ImageRepositories[name]
		if repo == "" || seenRepo[repo] {
			return fmt.Errorf("qualified target must pin three distinct component repositories")
		}
		seenRepo[repo] = true
	}
	seenEndpoint := map[string]bool{}
	for _, raw := range t.HealthURLs {
		u, err := url.ParseRequestURI(raw)
		if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
			(u.Scheme != "https" && !(t.Environment == "staging" && u.Scheme == "http")) {
			return fmt.Errorf("qualified target requires three explicit service health endpoints")
		}
		endpoint := strings.ToLower(u.Host) + u.EscapedPath()
		if seenEndpoint[endpoint] {
			return fmt.Errorf("qualified target health endpoints must be distinct")
		}
		seenEndpoint[endpoint] = true
	}
	return nil
}

// ReleaseHealthPolicy is the normalized, operator-owned readiness window for
// one allowlisted release target.
type ReleaseHealthPolicy struct {
	MaxAttempts   int
	RetryInterval time.Duration
	Timeout       time.Duration
}

// HealthReadinessPolicy validates and normalizes the optional target settings.
// Omitting them preserves the original single health-check attempt.
func (target ReleaseTargetConfig) HealthReadinessPolicy() (ReleaseHealthPolicy, error) {
	maxAttempts := target.HealthMaxAttempts
	if maxAttempts == 0 {
		maxAttempts = 1
	}
	if maxAttempts < 1 || maxAttempts > 60 {
		return ReleaseHealthPolicy{}, errors.New("health_max_attempts must be between 1 and 60, or 0 for the single-attempt default")
	}
	retryInterval, err := releaseDuration(
		target.HealthRetryInterval,
		2*time.Second,
		100*time.Millisecond,
		30*time.Second,
		"health_retry_interval",
	)
	if err != nil {
		return ReleaseHealthPolicy{}, err
	}
	timeout, err := releaseDuration(
		target.HealthTimeout,
		10*time.Second,
		1*time.Second,
		10*time.Minute,
		"health_timeout",
	)
	if err != nil {
		return ReleaseHealthPolicy{}, err
	}
	if maxAttempts > 1 && retryInterval >= timeout {
		return ReleaseHealthPolicy{}, errors.New("health_retry_interval must be shorter than health_timeout")
	}
	return ReleaseHealthPolicy{
		MaxAttempts:   maxAttempts,
		RetryInterval: retryInterval,
		Timeout:       timeout,
	}, nil
}

const DefaultConfigPath = "/etc/fleetdeck/config.toml"

func DefaultConfig() *Config {
	return &Config{
		Server: ServerConfig{
			BasePath: "/opt/fleetdeck",
		},
		Traefik: TraefikConfig{
			Network:      "traefik_default",
			Entrypoint:   "websecure",
			CertResolver: "letsencrypt",
		},
		Defaults: DefaultsConfig{
			Template:        "node",
			PostgresVersion: "15-alpine",
		},
		Backup: BackupConfig{
			BasePath:         "/opt/fleetdeck/backups",
			MaxManualBackups: 10,
			MaxSnapshots:     20,
			MaxAgeDays:       30,
			MaxTotalSizeGB:   5,
			AutoSnapshot:     true,
		},
		Discovery: DiscoveryConfig{
			SearchPaths:  []string{"/opt/fleetdeck", "/home", "/srv"},
			ExcludePaths: []string{".cache", ".local", "node_modules", ".git", "vendor"},
		},
		Audit: AuditConfig{
			Enabled: true,
			LogPath: "/var/log/fleetdeck/audit.log",
		},
		Monitoring: MonitoringConfig{
			Enabled:   false,
			Interval:  "30s",
			Timeout:   "10s",
			Threshold: 3,
		},
		DNS: DNSConfig{
			Provider: "cloudflare",
		},
		Deploy: DeployConfig{
			Strategy:       "basic",
			DefaultProfile: "server",
			Timeout:        "5m",
		},
	}
}

func Load(path string) (*Config, error) {
	if path == "" {
		path = DefaultConfigPath
		if userPath, err := UserConfigPath(); err == nil {
			if _, err := os.Stat(userPath); err == nil {
				path = userPath
			} else if !os.IsNotExist(err) {
				return nil, err
			}
		}
	}

	cfg := DefaultConfig()

	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			applyEnvOverrides(cfg)
			applyLocalBasePath(cfg)
			if err := cfg.Validate(); err != nil {
				return nil, err
			}
			return cfg, nil
		}
		return nil, err
	}

	if err := toml.Unmarshal(data, cfg); err != nil {
		return nil, err
	}

	// Environment variables take precedence over config file values.
	// This allows keeping secrets out of config.toml entirely.
	applyEnvOverrides(cfg)

	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return cfg, nil
}

// minEncryptionKeyChars is the floor we enforce on FLEETDECK_ENCRYPTION_KEY.
// PBKDF2 derives a 32-byte AES key from any length input, so a short
// passphrase technically works — but a 6-character key gives a dictionary
// attacker maybe 10^11 guesses against a compromised DB copy, which is
// well within reach. 16 chars of genuinely random material is the floor
// where brute force stops being the easy path. Fail-loud-on-startup so
// operators hit this at deploy time rather than after a breach.
const minEncryptionKeyChars = 16

// Validate returns an error for config values that would make runtime
// fail weirdly. Keep this list focused on things that are either
// security-critical or produce exotic failure modes — we'd rather users
// start with sensible defaults than drown in validation errors.
func (c *Config) Validate() error {
	if c == nil {
		return fmt.Errorf("nil config")
	}

	// Encryption key (only validated if one is set — an unset key
	// is a legitimate local-dev config that just skips secret encryption).
	if k := c.Server.EncryptionKey; k != "" && len(k) < minEncryptionKeyChars {
		return fmt.Errorf("FLEETDECK_ENCRYPTION_KEY must be at least %d characters (got %d); generate one with `openssl rand -hex 32`",
			minEncryptionKeyChars, len(k))
	}

	// Deploy strategy must be one of the known values; typos in
	// config.toml otherwise surface as 'unknown strategy' at deploy
	// time which is much later than first read.
	switch c.Deploy.Strategy {
	case "", "basic", "bluegreen", "rolling":
	default:
		return fmt.Errorf("invalid deploy.strategy %q (want basic|bluegreen|rolling)", c.Deploy.Strategy)
	}

	// Deploy default profile — same rationale. Empty is fine (handler
	// falls back to detection); a wrong string is a typo.
	switch c.Deploy.DefaultProfile {
	case "", "bare", "server", "saas", "static", "worker", "fullstack":
	default:
		return fmt.Errorf("invalid deploy.default_profile %q (want bare|server|saas|static|worker|fullstack)", c.Deploy.DefaultProfile)
	}

	// DNS provider — we only implement cloudflare today; fail early
	// if someone sets 'route53' in config.toml expecting it to work.
	switch c.DNS.Provider {
	case "", "cloudflare":
	default:
		return fmt.Errorf("invalid dns.provider %q (supported: cloudflare)", c.DNS.Provider)
	}

	// MaxConcurrentDeploys must be non-negative. Zero is the "use the
	// default" sentinel; negative would panic channel creation.
	if c.Server.MaxConcurrentDeploys < 0 {
		return fmt.Errorf("server.max_concurrent_deploys must be >= 0, got %d", c.Server.MaxConcurrentDeploys)
	}

	// Backup retention counters — negative values are always a typo.
	if c.Backup.MaxManualBackups < 0 || c.Backup.MaxSnapshots < 0 || c.Backup.MaxAgeDays < 0 || c.Backup.MaxTotalSizeGB < 0 {
		return fmt.Errorf("backup retention fields must be >= 0")
	}

	if err := validateReleaseConfig(c.Release); err != nil {
		return err
	}

	return nil
}

var releaseDigestPattern = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)
var releaseIdentifierPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,127}$`)

func validateReleaseConfig(release ReleaseConfig) error {
	if !release.Enabled {
		return nil
	}
	if len(release.Targets) == 0 {
		return fmt.Errorf("release.enabled requires at least one allowlisted target")
	}
	if release.AllowProduction {
		if release.ProductionBackupCommand == "" ||
			!filepath.IsAbs(release.ProductionBackupCommand) ||
			strings.ContainsRune(release.ProductionBackupCommand, '\x00') {
			return fmt.Errorf("release.allow_production requires an absolute production_backup_command")
		}
	}
	for id, target := range release.Targets {
		if target.Maintenance != nil {
			if target.Maintenance.Qualification != nil && id != target.Project {
				return fmt.Errorf("qualified target must equal its bound project")
			}
			if err := target.ValidateMaintenance(); err != nil {
				return fmt.Errorf("release target %s: %w", id, err)
			}
			for otherID, other := range release.Targets {
				if otherID != id && other.Project == target.Project {
					return fmt.Errorf("maintenance project must not be shared by multiple release targets")
				}
			}
		}
		if !releaseIdentifierPattern.MatchString(id) {
			return fmt.Errorf("release target id %q is invalid", id)
		}
		for name, value := range map[string]string{
			"project": target.Project, "profile": target.Profile, "health_profile": target.HealthProfile,
		} {
			if !releaseIdentifierPattern.MatchString(value) {
				return fmt.Errorf("release.targets.%s.%s is invalid", id, name)
			}
		}
		if target.Environment != "staging" && target.Environment != "production" {
			return fmt.Errorf("release.targets.%s.environment must be staging or production", id)
		}
		if target.Environment == "production" && !release.AllowProduction {
			return fmt.Errorf("release target %s is production but release.allow_production is false", id)
		}
		if target.ComposeFile == "" || filepath.IsAbs(target.ComposeFile) || filepath.Base(target.ComposeFile) != target.ComposeFile {
			return fmt.Errorf("release.targets.%s.compose_file must be a single relative filename", id)
		}
		if len(target.HealthURLs) == 0 || len(target.HealthURLs) > 16 {
			return fmt.Errorf("release.targets.%s.health_urls must contain between 1 and 16 URLs", id)
		}
		for _, rawURL := range target.HealthURLs {
			parsed, err := url.Parse(rawURL)
			if err != nil || parsed.Host == "" || parsed.User != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") {
				return fmt.Errorf("release.targets.%s.health_urls contains an invalid URL", id)
			}
			if target.Environment == "production" && parsed.Scheme != "https" {
				return fmt.Errorf("release.targets.%s production health URLs must use https", id)
			}
		}
		if _, err := target.HealthReadinessPolicy(); err != nil {
			return fmt.Errorf("release.targets.%s.%w", id, err)
		}
		if (target.MigrationService == "") != (len(target.MigrationArgs) == 0) {
			return fmt.Errorf("release.targets.%s migration service and args must be configured together", id)
		}
		if target.MigrationService != "" && !releaseIdentifierPattern.MatchString(target.MigrationService) {
			return fmt.Errorf("release.targets.%s.migration_service is invalid", id)
		}
		for _, arg := range target.MigrationArgs {
			if arg == "" || strings.ContainsRune(arg, '\x00') || len(arg) > 512 {
				return fmt.Errorf("release.targets.%s.migration_args contains an invalid argument", id)
			}
		}
	}
	return nil
}

func releaseDuration(raw string, fallback, minimum, maximum time.Duration, name string) (time.Duration, error) {
	if raw == "" {
		return fallback, nil
	}
	parsed, err := time.ParseDuration(raw)
	if err != nil || parsed < minimum || parsed > maximum {
		return 0, fmt.Errorf("%s must be a duration between %s and %s", name, minimum, maximum)
	}
	return parsed, nil
}

// applyLocalBasePath detects when running locally (not on a server where
// /opt/fleetdeck exists) and switches the base path to a user-local directory.
// This avoids requiring FLEETDECK_BASE_PATH for local CLI usage.
// It only applies when no env override was set and the default path doesn't exist.
func applyLocalBasePath(cfg *Config) {
	// If the user explicitly set FLEETDECK_BASE_PATH, respect it.
	if os.Getenv("FLEETDECK_BASE_PATH") != "" {
		return
	}

	// If the default /opt/fleetdeck exists (we're on the server), keep it.
	if _, err := os.Stat(cfg.Server.BasePath); err == nil {
		return
	}

	// Use ~/.local/share/fleetdeck as the local base path.
	home := os.Getenv("HOME")
	if home == "" {
		return
	}

	localPath := filepath.Join(home, ".local", "share", "fleetdeck")
	cfg.Server.BasePath = localPath
}

// applyEnvOverrides reads sensitive values from environment variables,
// overriding any values set in the config file. This is the recommended
// way to configure secrets in production.
func applyEnvOverrides(cfg *Config) {
	if v := os.Getenv("FLEETDECK_API_TOKEN"); v != "" {
		cfg.Server.APIToken = v
	}
	if v := os.Getenv("FLEETDECK_METRICS_TOKEN"); v != "" {
		cfg.Server.MetricsToken = v
	}
	if v := os.Getenv("FLEETDECK_WEBHOOK_SECRET"); v != "" {
		cfg.Server.WebhookSecret = v
	}
	if v := os.Getenv("FLEETDECK_ENCRYPTION_KEY"); v != "" {
		cfg.Server.EncryptionKey = v
	}
	if v := os.Getenv("FLEETDECK_BASE_PATH"); v != "" {
		cfg.Server.BasePath = v
	}
	if v := os.Getenv("FLEETDECK_DOMAIN"); v != "" {
		cfg.Server.Domain = v
	}
	if v := os.Getenv("FLEETDECK_BACKUP_PATH"); v != "" {
		cfg.Backup.BasePath = v
	}
	if v := os.Getenv("FLEETDECK_DNS_TOKEN"); v != "" {
		cfg.DNS.APIToken = v
	}
	if v := os.Getenv("FLEETDECK_MONITORING_WEBHOOK"); v != "" {
		cfg.Monitoring.WebhookURL = v
	}
	if v := os.Getenv("FLEETDECK_MONITORING_SLACK"); v != "" {
		cfg.Monitoring.SlackURL = v
	}
	if v := os.Getenv("FLEETDECK_TELEGRAM_CONFIG"); v != "" {
		cfg.Monitoring.TelegramConfigFile = v
	}
}

func (c *Config) Save(path string) error {
	if path == "" {
		path = DefaultConfigPath
	}

	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}

	data, err := toml.Marshal(c)
	if err != nil {
		return err
	}

	return os.WriteFile(path, data, 0600)
}

func (c *Config) ProjectPath(name string) string {
	return filepath.Join(c.Server.BasePath, name)
}

func (c *Config) DBPath() string {
	return filepath.Join(c.Server.BasePath, "fleetdeck.db")
}

func (c *Config) BackupPath(projectName string) string {
	return filepath.Join(c.Backup.BasePath, projectName)
}
