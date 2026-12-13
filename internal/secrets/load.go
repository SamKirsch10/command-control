package secrets

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"

	"golang.org/x/crypto/ssh"

	"github.com/samkirsch10/command-control/internal/store"
)

// Source says where the master key comes from (secrets.* config).
type Source struct {
	// Key is a base64 master key given inline (secrets.master_key).
	Key string
	// KeyFile holds a base64 master key (secrets.master_key_file).
	KeyFile string
	// PreviousKeyFiles hold retired keys still needed for decryption.
	PreviousKeyFiles []string
	// DataDir is where a key is generated when none is configured.
	DataDir string
	// Dialect decides whether generating a key is allowed (SQLite only).
	Dialect store.Dialect
}

// GeneratedKeyFile is the key file created under data_dir when no master key
// is configured (SQLite only, D-063).
const GeneratedKeyFile = "master.key"

// LoadKeyring builds the keyring from configuration. With SQLite and no key
// configured, it generates <data_dir>/master.key on first start. Postgres
// deployments must configure a key: replicas need the same one and data_dir
// isn't shared between them.
func LoadKeyring(src Source, logger *slog.Logger) (*Keyring, error) {
	if src.Key != "" && src.KeyFile != "" {
		return nil, errors.New("set only one of secrets.master_key and secrets.master_key_file")
	}
	var current Key
	var err error
	switch {
	case src.Key != "":
		if current, err = ParseKey(src.Key); err != nil {
			return nil, fmt.Errorf("secrets.master_key: %w", err)
		}
	case src.KeyFile != "":
		if current, err = readKeyFile(src.KeyFile); err != nil {
			return nil, fmt.Errorf("secrets.master_key_file: %w", err)
		}
	case src.Dialect == store.DialectSQLite:
		if current, err = loadOrGenerate(filepath.Join(src.DataDir, GeneratedKeyFile), logger); err != nil {
			return nil, err
		}
	default:
		return nil, errors.New("secrets.master_key_file is required with Postgres: every server replica must use the same master key " +
			"(generate one with `command-control admin secrets generate-key`)")
	}

	var previous []Key
	for _, f := range src.PreviousKeyFiles {
		k, err := readKeyFile(f)
		if err != nil {
			return nil, fmt.Errorf("secrets.previous_master_key_files: %w", err)
		}
		previous = append(previous, k)
	}
	return NewKeyring(current, previous...), nil
}

func readKeyFile(path string) (Key, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return Key{}, err
	}
	k, err := ParseKey(string(b))
	if err != nil {
		return Key{}, fmt.Errorf("%s: %w", path, err)
	}
	return k, nil
}

func loadOrGenerate(path string, logger *slog.Logger) (Key, error) {
	k, err := readKeyFile(path)
	if !errors.Is(err, fs.ErrNotExist) {
		return k, err
	}
	encoded, err := GenerateKey()
	if err != nil {
		return Key{}, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return Key{}, err
	}
	// O_EXCL: never overwrite a key file that appeared concurrently.
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return readKeyFile(path)
	}
	if err != nil {
		return Key{}, fmt.Errorf("create master key file: %w", err)
	}
	if _, err := f.WriteString(encoded + "\n"); err != nil {
		f.Close()
		return Key{}, err
	}
	if err := f.Close(); err != nil {
		return Key{}, err
	}
	if logger != nil {
		logger.Warn("generated a new master key; back it up, credentials cannot be decrypted without it", "path", path)
	}
	return ParseKey(encoded)
}

// CanarySetting stores a value sealed with the master key, so a server
// started with the wrong key fails at startup instead of at first use.
const CanarySetting = "secrets.canary"

const canaryPlaintext = "command-control"

// VerifyCanary checks that the keyring can open the database's canary,
// creating the canary on first start.
func VerifyCanary(ctx context.Context, st store.SettingQueries, k *Keyring) error {
	s, err := st.GetSetting(ctx, CanarySetting)
	if errors.Is(err, store.ErrNotFound) {
		sealed, err := k.Seal([]byte(canaryPlaintext), SettingAAD(CanarySetting))
		if err != nil {
			return err
		}
		if _, err = st.CreateSetting(ctx, CanarySetting, sealed); !errors.Is(err, store.ErrConflict) {
			return err
		}
		// Another replica created it first; verify theirs.
		s, err = st.GetSetting(ctx, CanarySetting)
	}
	if err != nil {
		return err
	}
	pt, err := k.Open(s.Value, SettingAAD(CanarySetting))
	if err != nil || string(pt) != canaryPlaintext {
		return fmt.Errorf("the configured master key does not match this database (key id %s; database sealed with %s). "+
			"If you rotated keys, list the old key in secrets.previous_master_key_files", k.CurrentKeyID(), KeyID(s.Value))
	}
	return nil
}

// Settings sealed with the master key. RewrapAll re-seals them.
var sealedSettings = []string{CanarySetting, "auth.session_key", "worker_ca.key", SSOSetting}

// SSOSetting holds the single sign-on settings, sealed because they include
// the OIDC client secret (D-099).
const SSOSetting = "auth.sso"

// SettingAAD is the associated data for a sealed setting.
func SettingAAD(key string) string { return "setting:" + key }

// CredentialAAD is the associated data for a credential's secret data.
func CredentialAAD(id string) string { return "credential:" + id }

// RewrapAll re-seals every encrypted value with the current master key. It
// returns how many values changed. Run it after adding a new master key and
// before removing the previous one.
func RewrapAll(ctx context.Context, st store.Store, k *Keyring) (int, error) {
	n := 0
	err := st.WithTx(ctx, func(q store.Queries) error {
		for _, key := range sealedSettings {
			s, err := q.GetSetting(ctx, key)
			if errors.Is(err, store.ErrNotFound) || (err == nil && !IsSealed(s.Value)) {
				continue
			}
			if err != nil {
				return err
			}
			out, changed, err := k.Rewrap(s.Value, SettingAAD(key))
			if err != nil {
				return fmt.Errorf("setting %s: %w", key, err)
			}
			if changed {
				if _, err := q.PutSetting(ctx, key, out); err != nil {
					return err
				}
				n++
			}
		}
		creds, err := q.ListAllCredentialSecrets(ctx)
		if err != nil {
			return err
		}
		for _, c := range creds {
			out, changed, err := k.Rewrap(c.SecretData, CredentialAAD(c.ID))
			if err != nil {
				return fmt.Errorf("credential %s: %w", c.ID, err)
			}
			if changed {
				if err := q.SetCredentialSecretData(ctx, c.ID, out); err != nil {
					return err
				}
				n++
			}
		}
		repos, err := q.ListAllRepositories(ctx)
		if err != nil {
			return err
		}
		for _, r := range repos {
			if r.WebhookSecret == "" {
				continue
			}
			out, changed, err := k.Rewrap(r.WebhookSecret, RepositoryWebhookAAD(r.ID))
			if err != nil {
				return fmt.Errorf("repository %s webhook secret: %w", r.ID, err)
			}
			if changed {
				r.WebhookSecret = out
				if _, err := q.UpdateRepository(ctx, r); err != nil {
					return err
				}
				n++
			}
		}
		hooks, err := q.ListAllWebhooks(ctx)
		if err != nil {
			return err
		}
		for _, w := range hooks {
			if w.Secret == "" {
				continue
			}
			out, changed, err := k.Rewrap(w.Secret, WebhookAAD(w.ID))
			if err != nil {
				return fmt.Errorf("webhook %s secret: %w", w.ID, err)
			}
			if changed {
				w.Secret = out
				if _, err := q.UpdateWebhook(ctx, w); err != nil {
					return err
				}
				n++
			}
		}
		execs, err := q.ListExecutionSecretOptions(ctx)
		if err != nil {
			return err
		}
		for _, ex := range execs {
			out, changed, err := k.Rewrap(ex.SecretOptions, ExecutionAAD(ex.ID))
			if err != nil {
				return fmt.Errorf("execution %s secret options: %w", ex.ID, err)
			}
			if changed {
				if err := q.SetExecutionSecretOptions(ctx, ex.ID, out); err != nil {
					return err
				}
				n++
			}
		}
		return nil
	})
	return n, err
}

// RepositoryWebhookAAD is the associated data for a repository's push
// webhook secret.
func RepositoryWebhookAAD(id string) string { return "repository-webhook:" + id }

// WebhookAAD is the associated data for a job webhook's secret.
func WebhookAAD(id string) string { return "webhook:" + id }

// ExecutionAAD is the associated data for an execution's sealed secret options.
func ExecutionAAD(id string) string { return "execution:" + id }

// SSHFingerprint is the OpenSSH-style SHA256 fingerprint of an
// authorized_keys-format public key, or "" if it doesn't parse.
func SSHFingerprint(authorizedKey string) string {
	k, _, _, _, err := ssh.ParseAuthorizedKey([]byte(authorizedKey))
	if err != nil {
		return ""
	}
	return ssh.FingerprintSHA256(k)
}
