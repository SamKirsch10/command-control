package service

import (
	"errors"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/crypto/ssh"

	"github.com/samkirsch10/command-control/internal/store"
)

// CredentialField describes one field of a credential type. The API and the
// UI forms are generated from these definitions.
type CredentialField struct {
	Name      string
	Label     string
	Help      string
	Secret    bool
	Required  bool
	Multiline bool
	Choices   []string
}

// CredentialType describes a credential type (D-049).
type CredentialType struct {
	Name        string
	Label       string
	Description string
	Fields      []CredentialField
	// FreeformSecrets means secrets are arbitrary NAME=value pairs (generic).
	FreeformSecrets bool
	validate        func(v *validator, fields, secrets map[string]string)
}

var becomeMethods = []string{"sudo", "su", "doas"}

var credentialTypes = []CredentialType{
	{
		Name: store.CredentialSSHKey, Label: "SSH private key",
		Description: "Log in to nodes with an SSH key, optionally escalating with sudo, su or doas.",
		Fields: []CredentialField{
			{Name: "username", Label: "Username", Help: "Used when neither the node nor the inventory sets a username."},
			{Name: "private_key", Label: "Private key", Secret: true, Required: true, Multiline: true, Help: "OpenSSH or PEM format."},
			{Name: "passphrase", Label: "Key passphrase", Secret: true},
			{Name: "become_method", Label: "Become method", Choices: becomeMethods},
			{Name: "become_password", Label: "Become password", Secret: true},
		},
		validate: validateSSHKey("private_key", "passphrase"),
	},
	{
		Name: store.CredentialSSHPassword, Label: "SSH password",
		Description: "Log in to nodes with a username and password.",
		Fields: []CredentialField{
			{Name: "username", Label: "Username", Help: "Used when neither the node nor the inventory sets a username."},
			{Name: "password", Label: "Password", Secret: true, Required: true},
			{Name: "become_method", Label: "Become method", Choices: becomeMethods},
			{Name: "become_password", Label: "Become password", Secret: true},
		},
	},
	{
		Name: store.CredentialAnsibleVault, Label: "Ansible Vault password",
		Description: "Decrypts Ansible Vault content in playbooks and inventories.",
		Fields: []CredentialField{
			{Name: "vault_id", Label: "Vault ID", Help: "Optional label, for playbooks using several vault IDs."},
			{Name: "vault_password", Label: "Vault password", Secret: true, Required: true},
		},
	},
	{
		Name: store.CredentialGit, Label: "Git",
		Description: "Clones private repositories, over HTTPS with a token or over SSH with a key.",
		Fields: []CredentialField{
			{Name: "username", Label: "Username", Help: "HTTPS only. Many hosts accept any value with a token."},
			{Name: "token", Label: "HTTPS token", Secret: true},
			{Name: "private_key", Label: "SSH private key", Secret: true, Multiline: true},
			{Name: "passphrase", Label: "Key passphrase", Secret: true},
		},
		validate: func(v *validator, fields, secrets map[string]string) {
			hasToken, hasKey := secrets["token"] != "", secrets["private_key"] != ""
			if hasToken == hasKey {
				v.add("secrets.token", "set exactly one of an HTTPS token or an SSH private key")
				return
			}
			if hasKey {
				validateSSHKey("private_key", "passphrase")(v, fields, secrets)
			}
		},
	},
	{
		Name: store.CredentialRegistry, Label: "Container registry",
		Description: "Pulls private execution environment images.",
		Fields: []CredentialField{
			{Name: "host", Label: "Registry host", Required: true, Help: "For example ghcr.io or registry.example.com:5000."},
			{Name: "username", Label: "Username"},
			{Name: "password", Label: "Password or token", Secret: true, Required: true},
		},
		validate: func(v *validator, fields, _ map[string]string) {
			h := fields["host"]
			v.check(h == "" || registryHostRe.MatchString(h), "fields.host", "must be a host name, optionally with :port, and no scheme")
		},
	},
	{
		Name: store.CredentialGeneric, Label: "Generic secrets",
		Description:     "Arbitrary NAME=value secrets, injected as environment variables (for example cloud API keys).",
		FreeformSecrets: true,
		validate: func(v *validator, _, secrets map[string]string) {
			v.check(len(secrets) > 0, "secrets", "set at least one secret")
			v.check(len(secrets) <= maxGenericSecrets, "secrets", "at most %d secrets", maxGenericSecrets)
			for k := range secrets {
				v.check(envNameRe.MatchString(k), "secrets."+k, "names must be letters, digits and _, not starting with a digit")
			}
		},
	},
}

var (
	registryHostRe = regexp.MustCompile(`^[A-Za-z0-9.-]+(:[0-9]{1,5})?$`)
	envNameRe      = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

const (
	maxGenericSecrets = 50
	maxSecretBytes    = 64 << 10
	maxFieldLength    = 1024
)

// CredentialTypes lists the credential types.
func CredentialTypes() []CredentialType { return credentialTypes }

// LookupCredentialType finds a credential type by name.
func LookupCredentialType(name string) (CredentialType, bool) {
	for _, t := range credentialTypes {
		if t.Name == name {
			return t, true
		}
	}
	return CredentialType{}, false
}

func (t CredentialType) field(name string) (CredentialField, bool) {
	for _, f := range t.Fields {
		if f.Name == name {
			return f, true
		}
	}
	return CredentialField{}, false
}

// validateCredential checks the complete (merged) fields and secrets.
func validateCredential(t CredentialType, fields, secrets map[string]string) error {
	var v validator
	for k, val := range fields {
		f, ok := t.field(k)
		switch {
		case !ok || f.Secret:
			v.add("fields."+k, "unknown field for %s credentials", t.Name)
		case len(val) > maxFieldLength:
			v.add("fields."+k, "must be at most %d characters", maxFieldLength)
		case len(f.Choices) > 0 && !slices.Contains(f.Choices, val):
			v.add("fields."+k, "must be one of %s", strings.Join(f.Choices, ", "))
		}
	}
	for k, val := range secrets {
		if !t.FreeformSecrets {
			if f, ok := t.field(k); !ok || !f.Secret {
				v.add("secrets."+k, "unknown secret for %s credentials", t.Name)
				continue
			}
		}
		v.check(len(val) <= maxSecretBytes, "secrets."+k, "must be at most %d bytes", maxSecretBytes)
	}
	for _, f := range t.Fields {
		if !f.Required {
			continue
		}
		if f.Secret {
			v.check(secrets[f.Name] != "", "secrets."+f.Name, "is required")
		} else {
			v.check(fields[f.Name] != "", "fields."+f.Name, "is required")
		}
	}
	if t.validate != nil && len(v.errs) == 0 {
		t.validate(&v, fields, secrets)
	}
	return v.err()
}

// validateSSHKey checks that a private key parses, decrypting it with the
// passphrase if it is encrypted, so typos surface at save time.
func validateSSHKey(keyField, passphraseField string) func(v *validator, _, secrets map[string]string) {
	return func(v *validator, _, secrets map[string]string) {
		key := secrets[keyField]
		if key == "" {
			return
		}
		_, err := ssh.ParseRawPrivateKey([]byte(key))
		var missing *ssh.PassphraseMissingError
		switch {
		case err == nil:
			if secrets[passphraseField] != "" {
				v.add("secrets."+passphraseField, "the private key is not encrypted; remove the passphrase")
			}
		case errors.As(err, &missing):
			if secrets[passphraseField] == "" {
				v.add("secrets."+passphraseField, "the private key is encrypted; a passphrase is required")
			} else if _, err := ssh.ParseRawPrivateKeyWithPassphrase([]byte(key), []byte(secrets[passphraseField])); err != nil {
				v.add("secrets."+passphraseField, "does not decrypt the private key")
			}
		default:
			v.add("secrets."+keyField, "is not a valid SSH private key")
		}
	}
}
