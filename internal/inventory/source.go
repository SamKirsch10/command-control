package inventory

import (
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/samkirsch10/command-control/internal/jobs"
	"github.com/samkirsch10/command-control/internal/store"
)

// Source configures where an Ansible inventory's nodes come from
// (sdd/inventory.md): a file or directory in a repository (ansible-file), or
// an inventory plugin (ansible-plugin) configured inline or by a file in a
// repository. It is stored as the inventory's source column.
type Source struct {
	Repository string `json:"repository,omitempty" yaml:"repository,omitempty"`
	Path       string `json:"path,omitempty" yaml:"path,omitempty"`
	// Plugin is the inventory plugin, such as amazon.aws.aws_ec2.
	Plugin string         `json:"plugin,omitempty" yaml:"plugin,omitempty"`
	Config map[string]any `json:"config,omitempty" yaml:"config,omitempty"`
	// RefreshInterval re-syncs a plugin inventory (default 15m, INV-P2).
	RefreshInterval jobs.Duration `json:"refresh_interval,omitempty" yaml:"refresh_interval,omitempty"`
	// Credentials are generic credentials exported to the plugin as
	// environment variables (INV-P3).
	Credentials []string `json:"credentials,omitempty" yaml:"credentials,omitempty"`
	// VaultCredentials decrypt vaulted variables (INV-A2a).
	VaultCredentials []string          `json:"vault_credentials,omitempty" yaml:"vault_credentials,omitempty"`
	Runtime          string            `json:"runtime,omitempty" yaml:"runtime,omitempty"`
	Image            string            `json:"image,omitempty" yaml:"image,omitempty"`
	Pull             string            `json:"pull,omitempty" yaml:"pull,omitempty"`
	WorkerSelector   map[string]string `json:"worker_selector,omitempty" yaml:"worker_selector,omitempty"`
}

// DefaultRefreshInterval re-syncs plugin inventories.
const DefaultRefreshInterval = 15 * time.Minute

// Normalize fills defaults for kind and tidies the path.
func (s *Source) Normalize(kind string) {
	if s.Path != "" {
		s.Path = jobs.CleanRepoPath(s.Path)
	}
	if s.Runtime == "" {
		s.Runtime = jobs.RuntimeAuto
	}
	if s.Pull == "" {
		s.Pull = jobs.PullMissing
	}
	if kind == store.InventoryAnsiblePlugin && s.RefreshInterval == 0 {
		s.RefreshInterval = jobs.Duration(DefaultRefreshInterval)
	}
}

// Problem is a validation problem at a field path.
type Problem struct{ Path, Message string }

var pluginRe = regexp.MustCompile(`^[a-z0-9_]+\.[a-z0-9_]+\.[a-z0-9_]+$`)

// Validate checks a source for kind; path prefixes problem paths.
func (s Source) Validate(kind, path string) []Problem {
	var out []Problem
	add := func(field, format string, args ...any) {
		out = append(out, Problem{Path: path + field, Message: fmt.Sprintf(format, args...)})
	}
	switch kind {
	case store.InventoryAnsibleFile:
		if s.Repository == "" {
			add(".repository", "required for ansible-file inventories")
		}
		if !jobs.RepoPath(s.Path) {
			add(".path", "must be a file or directory in the repository, such as inventory/hosts.ini or inventory/prod")
		}
		if s.Plugin != "" || len(s.Config) > 0 || len(s.Credentials) > 0 || s.RefreshInterval != 0 {
			add("", "plugin, config, credentials and refresh_interval are for ansible-plugin inventories")
		}
	case store.InventoryAnsiblePlugin:
		if !pluginRe.MatchString(s.Plugin) {
			add(".plugin", "must be a fully qualified plugin name, such as amazon.aws.aws_ec2")
		}
		switch {
		case len(s.Config) > 0 && s.Path != "":
			add("", "set only one of config and path")
		case s.Path != "":
			if s.Repository == "" {
				add(".repository", "required with path")
			}
			if !jobs.RepoPath(s.Path) {
				add(".path", "must be a path in the repository")
			}
		case s.Repository != "":
			add(".repository", "only used with path")
		}
		if ri := time.Duration(s.RefreshInterval); ri != 0 && (ri < time.Minute || ri > 24*time.Hour) {
			add(".refresh_interval", "must be between 1m and 24h")
		}
	default:
		if s.Repository != "" || s.Path != "" || s.Plugin != "" || len(s.Config) > 0 || len(s.Credentials) > 0 {
			add("", "static inventories have no source")
		}
		return out
	}
	if s.Runtime != jobs.RuntimeAuto && s.Runtime != jobs.RuntimeHost && s.Runtime != jobs.RuntimeContainer {
		add(".runtime", "must be auto, host or container")
	}
	if s.Pull != jobs.PullMissing && s.Pull != jobs.PullAlways && s.Pull != jobs.PullNever {
		add(".pull", "must be missing, always or never")
	}
	if s.Image != "" && !jobs.ValidImage(s.Image) {
		add(".image", "is not a valid image reference")
	}
	for _, k := range slices.Sorted(maps.Keys(s.WorkerSelector)) {
		if err := jobs.ValidLabel(k, s.WorkerSelector[k]); err != nil {
			add(".worker_selector", "%v", err)
		}
	}
	return out
}

// Task is the inventory sync task for an inventory with this source.
func (s Source) Task(inventoryID, kind string) (*jobs.InventorySync, error) {
	t := &jobs.InventorySync{
		InventoryID: inventoryID, Kind: kind, Repository: s.Repository, Path: s.Path, Plugin: s.Plugin,
		EnvCredentials: s.Credentials, VaultCredentials: s.VaultCredentials, Runtime: s.Runtime, Image: s.Image, Pull: s.Pull,
	}
	if len(s.Config) > 0 {
		// The plugin reads its config from a file: the plugin line plus the
		// inline settings.
		cfg := maps.Clone(s.Config)
		cfg["plugin"] = s.Plugin
		b, err := yaml.Marshal(cfg)
		if err != nil {
			return nil, fmt.Errorf("plugin config: %w", err)
		}
		t.Config = string(b)
	}
	return t, nil
}

// ParseSource decodes a stored source.
func ParseSource(raw json.RawMessage) (Source, error) {
	var s Source
	if len(raw) == 0 {
		return s, nil
	}
	err := json.Unmarshal(raw, &s)
	return s, err
}
