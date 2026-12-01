// Package config defines the configuration for each run mode and loads it from
// defaults, a YAML file, COMMAND_CONTROL_* environment variables and flags, in
// increasing order of precedence (D-030, sdd/configuration.md).
//
// Every leaf field is addressable by its YAML path (e.g. "http.listen"), which
// derives its environment variable (COMMAND_CONTROL_HTTP_LISTEN) and its flag
// (--http-listen). Fields tagged `secret:"true"` are redacted when printed and
// also accept a <NAME>_FILE environment variable.
package config

import (
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Server is the configuration for `command-control server` and `standalone`.
type Server struct {
	DataDir  string   `yaml:"data_dir" help:"directory for local state (SQLite database, workspaces)"`
	HTTP     HTTP     `yaml:"http"`
	GRPC     GRPC     `yaml:"grpc"`
	Database Database `yaml:"database"`
	Auth     Auth     `yaml:"auth"`
	Secrets  Secrets  `yaml:"secrets"`
	// Ansible configures the embedded worker in standalone mode.
	Ansible  Ansible  `yaml:"ansible"`
	Webhooks Webhooks `yaml:"webhooks"`
	// Logs is where execution output is kept (STO-L*, D-102).
	Logs    Logs    `yaml:"logs"`
	Log     Log     `yaml:"log"`
	Metrics Metrics `yaml:"metrics"`
}

// Logs chooses the execution output store (D-014, D-102).
type Logs struct {
	Store string  `yaml:"store" help:"where execution output is kept: filesystem (one server), db, s3 or gcs (several servers)"`
	S3    LogsS3  `yaml:"s3"`
	GCS   LogsGCS `yaml:"gcs"`
}

// LogsS3 is an S3 or S3-compatible bucket for finished output.
type LogsS3 struct {
	Endpoint        string `yaml:"endpoint" help:"S3 endpoint URL, such as https://s3.us-east-1.amazonaws.com"`
	Region          string `yaml:"region" help:"bucket region (optional for most S3-compatible services)"`
	Bucket          string `yaml:"bucket" help:"bucket for finished output"`
	Prefix          string `yaml:"prefix" help:"key prefix for output objects, such as executions/"`
	AccessKeyID     string `yaml:"access_key_id" help:"static access key; without one the AWS credential chain is used"`
	SecretAccessKey string `yaml:"secret_access_key" secret:"true" help:"static secret key; prefer secret_access_key_file"`
	PathStyle       bool   `yaml:"path_style" help:"address the bucket in the URL path (MinIO and most S3-compatible services)"`
}

// LogsGCS is a Google Cloud Storage bucket for finished output.
type LogsGCS struct {
	Bucket          string `yaml:"bucket" help:"bucket for finished output"`
	Prefix          string `yaml:"prefix" help:"object name prefix, such as executions/"`
	CredentialsFile string `yaml:"credentials_file" help:"service account key file; without one Application Default Credentials are used"`
}

// Webhooks limits job webhook requests (TRG-W6).
type Webhooks struct {
	RateLimit int `yaml:"rate_limit" help:"authenticated requests per minute each job webhook accepts on this server; 0 turns the limit off"`
	Burst     int `yaml:"burst" help:"requests a job webhook accepts at once before rate_limit applies"`
}

// Worker is the configuration for `command-control worker`.
type Worker struct {
	DataDir       string            `yaml:"data_dir" help:"directory for local worker state"`
	Server        string            `yaml:"server" help:"server gRPC address (host:port)"`
	JoinToken     string            `yaml:"join_token" secret:"true" help:"join token for first enrollment (D-040); prefer join_token_file"`
	JoinTokenFile string            `yaml:"join_token_file" help:"file containing the join token used for first enrollment"`
	Name          string            `yaml:"name" help:"worker name (defaults to the hostname)"`
	Labels        map[string]string `yaml:"labels" help:"worker labels as k=v,k2=v2"`
	Capacity      int               `yaml:"capacity" help:"maximum concurrent executions"`
	DrainTimeout  time.Duration     `yaml:"drain_timeout" help:"on shutdown, how long running executions get to finish before they are canceled"`
	Ansible       Ansible           `yaml:"ansible"`
	Log           Log               `yaml:"log"`
	Metrics       Metrics           `yaml:"metrics"`
}

type HTTP struct {
	Listen    string `yaml:"listen" help:"HTTP listen address for the UI and API"`
	PublicURL string `yaml:"public_url" help:"externally reachable base URL"`
	TLS       TLS    `yaml:"tls"`
}

type TLS struct {
	CertFile string `yaml:"cert_file" help:"TLS certificate file (omit when terminating TLS at a proxy)"`
	KeyFile  string `yaml:"key_file" help:"TLS private key file"`
}

type Database struct {
	DSN         string `yaml:"dsn" secret:"true" help:"database DSN: sqlite:///path/to.db or postgres://... (default: SQLite in data_dir)"`
	AutoMigrate bool   `yaml:"auto_migrate" help:"apply pending migrations on startup"`
}

type Auth struct {
	SessionKey             string        `yaml:"session_key" secret:"true" help:"base64 key (32+ bytes) that signs session cookies (default: generated once and stored in the database)"`
	SessionTTL             time.Duration `yaml:"session_ttl" help:"idle session lifetime; sessions in use are renewed"`
	SessionMaxAge          time.Duration `yaml:"session_max_age" help:"absolute session lifetime after sign-in"`
	BootstrapAdminPassword string        `yaml:"bootstrap_admin_password" secret:"true" help:"password for the initial admin user (default: generated and logged once)"`
}

// Ansible configures how a worker runs Ansible steps (D-005, D-023, D-028).
type Ansible struct {
	ContainerRuntime string   `yaml:"container_runtime" help:"container CLI for execution environments: auto (podman, then docker), podman, docker or nerdctl"`
	DefaultImage     string   `yaml:"default_image" help:"execution environment image when a step runs in a container and names none"`
	ContainerNetwork string   `yaml:"container_network" help:"network for execution environment containers (empty: the runtime's default)"`
	PlaybookRoots    []string `yaml:"playbook_roots" help:"directories playbooks must be in, comma-separated (empty: any absolute path)"`
}

// DefaultEEImage is the project-published execution environment (D-028, D-039).
const DefaultEEImage = "ghcr.io/samkirsch10/command-control-ee:latest"

func defaultAnsible() Ansible {
	return Ansible{ContainerRuntime: "auto", DefaultImage: DefaultEEImage}
}

func (a Ansible) validate() error {
	switch a.ContainerRuntime {
	case "auto", "podman", "docker", "nerdctl":
	default:
		return fmt.Errorf("ansible.container_runtime must be auto, podman, docker or nerdctl, got %q", a.ContainerRuntime)
	}
	for _, r := range a.PlaybookRoots {
		if !filepath.IsAbs(r) {
			return fmt.Errorf("ansible.playbook_roots: %q is not an absolute path", r)
		}
	}
	return nil
}

type Secrets struct {
	MasterKey              string   `yaml:"master_key" secret:"true" help:"base64 32-byte key that encrypts credentials; prefer master_key_file"`
	MasterKeyFile          string   `yaml:"master_key_file" help:"file holding the base64 master key (SQLite default: <data_dir>/master.key, generated; required with Postgres)"`
	PreviousMasterKeyFiles []string `yaml:"previous_master_key_files" help:"retired master keys still needed for decryption, comma-separated"`
}

type Log struct {
	Level  string `yaml:"level" help:"log level: debug, info, warn, error"`
	Format string `yaml:"format" help:"log format: json or text"`
}

// GRPC is the worker gateway (D-013, D-040).
type GRPC struct {
	Listen         string        `yaml:"listen" help:"worker gateway listen address (mTLS); empty disables remote workers in standalone mode"`
	CA             CA            `yaml:"ca"`
	WorkerCertTTL  time.Duration `yaml:"worker_cert_ttl" help:"lifetime of worker certificates; workers renew at 2/3 of it"`
	HeartbeatGrace time.Duration `yaml:"heartbeat_grace" help:"how long a disconnected worker's executions keep running before they are marked lost"`
	LeaseTimeout   time.Duration `yaml:"lease_timeout" help:"how long a dispatched execution waits for its worker to start it before it is queued again"`
}

// CA overrides the built-in worker CA with files.
type CA struct {
	CertFile string `yaml:"cert_file" help:"worker CA certificate (default: the built-in CA, stored in the database)"`
	KeyFile  string `yaml:"key_file" help:"worker CA private key"`
}

type Metrics struct {
	Listen string `yaml:"listen" help:"separate listen address for /metrics (empty: serve on the main listener)"`
}

// DefaultServer returns the built-in server defaults. Running with no config at
// all is valid (zero-config standalone).
func DefaultServer() Server {
	return Server{
		DataDir: "./data",
		HTTP:    HTTP{Listen: ":8080"},
		GRPC: GRPC{
			Listen: ":8443", WorkerCertTTL: 30 * 24 * time.Hour, HeartbeatGrace: 5 * time.Minute, LeaseTimeout: time.Minute,
		},
		Database: Database{AutoMigrate: true},
		Auth:     Auth{SessionTTL: 12 * time.Hour, SessionMaxAge: 7 * 24 * time.Hour},
		Ansible:  defaultAnsible(),
		Webhooks: Webhooks{RateLimit: 60, Burst: 20},
		Logs:     Logs{Store: "filesystem"},
		Log:      Log{Level: "info", Format: "json"},
	}
}

// DefaultWorker returns the built-in worker defaults.
func DefaultWorker() Worker {
	return Worker{
		DataDir:      "./data/worker",
		Capacity:     4,
		DrainTimeout: 30 * time.Second,
		Ansible:      defaultAnsible(),
		Log:          Log{Level: "info", Format: "json"},
		Metrics:      Metrics{Listen: ":9091"},
	}
}

// DatabaseDSN returns the configured DSN, or the SQLite default inside data_dir.
func (s Server) DatabaseDSN() string {
	if s.Database.DSN != "" {
		return s.Database.DSN
	}
	return "sqlite://" + filepath.Join(s.DataDir, "command-control.db")
}

// Validate checks the server configuration for invalid combinations.
func (s Server) Validate() error {
	var errs []error
	if s.DataDir == "" {
		errs = append(errs, errors.New("data_dir must not be empty"))
	}
	if s.HTTP.Listen == "" {
		errs = append(errs, errors.New("http.listen must not be empty"))
	}
	if (s.HTTP.TLS.CertFile == "") != (s.HTTP.TLS.KeyFile == "") {
		errs = append(errs, errors.New("http.tls.cert_file and http.tls.key_file must be set together"))
	}
	if (s.GRPC.CA.CertFile == "") != (s.GRPC.CA.KeyFile == "") {
		errs = append(errs, errors.New("grpc.ca.cert_file and grpc.ca.key_file must be set together"))
	}
	if s.GRPC.WorkerCertTTL < time.Hour {
		errs = append(errs, errors.New("grpc.worker_cert_ttl must be at least 1h"))
	}
	if s.GRPC.HeartbeatGrace < 30*time.Second || s.GRPC.LeaseTimeout < 10*time.Second {
		errs = append(errs, errors.New("grpc.heartbeat_grace must be at least 30s and grpc.lease_timeout at least 10s"))
	}
	if s.Webhooks.RateLimit < 0 || (s.Webhooks.RateLimit > 0 && s.Webhooks.Burst < 1) {
		errs = append(errs, errors.New("webhooks.rate_limit must not be negative, and webhooks.burst must be at least 1"))
	}
	if s.Auth.SessionTTL <= 0 {
		errs = append(errs, errors.New("auth.session_ttl must be positive"))
	}
	if s.Auth.SessionMaxAge < s.Auth.SessionTTL {
		errs = append(errs, errors.New("auth.session_max_age must be at least auth.session_ttl"))
	}
	errs = append(errs, s.Logs.validate(), s.Log.validate(), s.Ansible.validate())
	return errors.Join(errs...)
}

func (l Logs) validate() error {
	switch l.Store {
	case "filesystem", "db":
	case "s3":
		if l.S3.Endpoint == "" || l.S3.Bucket == "" {
			return errors.New("logs.store s3 needs logs.s3.endpoint and logs.s3.bucket")
		}
		if (l.S3.AccessKeyID == "") != (l.S3.SecretAccessKey == "") {
			return errors.New("logs.s3.access_key_id and logs.s3.secret_access_key must be set together")
		}
	case "gcs":
		if l.GCS.Bucket == "" {
			return errors.New("logs.store gcs needs logs.gcs.bucket")
		}
	default:
		return fmt.Errorf("logs.store must be filesystem, db, s3 or gcs, not %q", l.Store)
	}
	return nil
}

// SecureCookies reports whether cookies should carry the Secure flag: when
// serving TLS directly, or when the public URL is HTTPS (TLS at a proxy).
func (s Server) SecureCookies() bool {
	return s.HTTP.TLS.CertFile != "" || strings.HasPrefix(strings.ToLower(s.HTTP.PublicURL), "https://")
}

// Validate checks the worker configuration for invalid combinations.
func (w Worker) Validate() error {
	var errs []error
	if w.DataDir == "" {
		errs = append(errs, errors.New("data_dir must not be empty"))
	}
	if w.Capacity < 1 {
		errs = append(errs, fmt.Errorf("capacity must be at least 1, got %d", w.Capacity))
	}
	if w.JoinToken != "" && w.JoinTokenFile != "" {
		errs = append(errs, errors.New("set only one of join_token and join_token_file"))
	}
	for k, v := range w.Labels {
		if k == "worker" {
			errs = append(errs, errors.New(`labels: "worker" is reserved: every worker has worker=<its name>`))
			continue
		}
		if !labelKeyRe.MatchString(k) || !labelValueRe.MatchString(v) {
			errs = append(errs, fmt.Errorf("labels: %s=%s: keys and values are up to 63 letters, digits and . _ / - (values also :)", k, v))
		}
	}
	errs = append(errs, w.Log.validate(), w.Ansible.validate())
	return errors.Join(errs...)
}

func (l Log) validate() error {
	var errs []error
	switch strings.ToLower(l.Level) {
	case "debug", "info", "warn", "error":
	default:
		errs = append(errs, fmt.Errorf("log.level must be one of debug, info, warn, error, got %q", l.Level))
	}
	switch l.Format {
	case "json", "text":
	default:
		errs = append(errs, fmt.Errorf("log.format must be json or text, got %q", l.Format))
	}
	return errors.Join(errs...)
}

// Label syntax, as in internal/jobs (config doesn't import it).
var (
	labelKeyRe   = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9._/-]{0,62})$`)
	labelValueRe = regexp.MustCompile(`^[A-Za-z0-9._:/-]{0,63}$`)
)
