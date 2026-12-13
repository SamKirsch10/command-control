package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"gopkg.in/yaml.v3"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/samkirsch10/command-control/internal/jobs"
	"github.com/samkirsch10/command-control/internal/logstore"
	"github.com/samkirsch10/command-control/internal/store"
)

// maxInventoryOutput bounds ansible-inventory's JSON output.
const maxInventoryOutput = 60 << 20

// inventorySync runs ansible-inventory --list for an Ansible inventory
// (D-024, D-029) and reports the JSON. Problems end the execution failed.
func (x *execution) inventorySync(ctx context.Context) {
	if err := x.runInventorySync(ctx); err != nil && ctx.Err() == nil {
		masked := x.out.masker.mask(err.Error())
		x.out.system(-1, "", "%s", masked)
		x.mu.Lock()
		x.systemErr = masked
		x.mu.Unlock()
	}
}

func (x *execution) runInventorySync(ctx context.Context) error {
	t := x.plan.Spec.InventorySync
	set := x.r.Ansible
	kind, bin, cli, err := set.runtime(&jobs.Ansible{Runtime: t.Runtime})
	if err != nil {
		return err
	}
	image := t.Image
	if kind == jobs.RuntimeHost {
		// ansible-inventory comes with ansible-playbook.
		bin = filepath.Join(filepath.Dir(bin), "ansible-inventory")
		if _, err := os.Stat(bin); err != nil {
			if bin, err = set.lookPath("ansible-inventory"); err != nil {
				return errors.New("ansible-inventory is not installed on this worker")
			}
		}
	} else if image == "" {
		if image = set.DefaultImage; image == "" {
			return errors.New("no execution environment image: set image on the inventory or ansible.default_image on the worker")
		}
	}

	wsDir, err := filepath.Abs(filepath.Join(set.WorkDir, x.plan.ExecutionID, "inventory"))
	if err != nil {
		return err
	}
	ws := workspace{dir: wsDir, container: kind == jobs.RuntimeContainer}
	if err := os.MkdirAll(ws.dir, 0o700); err != nil {
		return err
	}
	defer func() {
		_ = os.RemoveAll(ws.dir)
		_ = os.Remove(filepath.Join(set.WorkDir, x.plan.ExecutionID))
	}()
	for _, d := range []string{"tmp", "home"} {
		if err := os.MkdirAll(ws.host(d), 0o700); err != nil {
			return err
		}
	}

	// The source: a file or directory in a repository, or a plugin config
	// (inline, written to the workspace with the plugin's file name).
	var projectDir, source, what string
	switch {
	case t.Path != "":
		var releaseRepo func()
		if projectDir, releaseRepo, err = x.repoDir(ctx, t.Repository); err != nil {
			return err
		}
		defer releaseRepo()
		if _, err := os.Stat(filepath.Join(projectDir, filepath.FromSlash(t.Path))); err != nil {
			return fmt.Errorf("the repository has no %s", t.Path)
		}
		source, what = filepath.Join(projectDir, filepath.FromSlash(t.Path)), t.Path
		if ws.container {
			source = "/runner/project/" + t.Path
		}
	case t.Config != "":
		short := t.Plugin[strings.LastIndex(t.Plugin, ".")+1:]
		rel := "inventory/" + short + ".yml" // plugins only accept files named for them
		if err := ws.write(rel, []byte(t.Config)); err != nil {
			return err
		}
		source, what = ws.inner(rel), t.Plugin
	default:
		return errors.New("the inventory has neither a path nor a plugin config")
	}

	// Only static formats for ansible-file; the named plugin for plugin
	// inventories (D-029, INV-P4).
	enabled := "ini,yaml"
	if t.Kind == store.InventoryAnsiblePlugin {
		enabled = t.Plugin + ",ini,yaml"
	}
	vars := map[string]string{
		"ANSIBLE_INVENTORY_ENABLED":         enabled,
		"ANSIBLE_INVENTORY_UNPARSED_FAILED": "True",
		"ANSIBLE_NOCOLOR":                   "1",
		"ANSIBLE_LOCAL_TEMP":                ws.inner("tmp"),
		"PYTHONUNBUFFERED":                  "1",
	}
	args := []string{"--list", "-i", source}
	defaultVault := ""
	for i, name := range t.VaultCredentials {
		c := x.plan.Credentials[name]
		if c == nil {
			return fmt.Errorf("vault credential %s is not available", name)
		}
		rel := fmt.Sprintf("vault/%d", i)
		if err := ws.write(rel, []byte(c.Secrets["vault_password"])); err != nil {
			return err
		}
		if id := c.Fields["vault_id"]; id != "" {
			args = append(args, "--vault-id", id+"@"+ws.inner(rel))
		} else {
			args = append(args, "--vault-password-file", ws.inner(rel))
		}
		if defaultVault == "" {
			defaultVault = ws.inner(rel)
		}
	}
	if defaultVault != "" {
		// Overrides a vault_password_file in the repository's ansible.cfg,
		// which usually names a file that isn't committed.
		vars["ANSIBLE_VAULT_PASSWORD_FILE"] = defaultVault
	}
	// Generic credentials become the plugin's environment (INV-P3).
	secretEnv := map[string]string{}
	for _, name := range t.EnvCredentials {
		c := x.plan.Credentials[name]
		if c == nil {
			return fmt.Errorf("credential %s is not available", name)
		}
		for k, v := range c.Secrets {
			if strings.ContainsAny(v, "\n\r") {
				return fmt.Errorf("credential %s: %s spans several lines, which environment variables can't hold", name, k)
			}
			secretEnv[k] = v
		}
	}

	runtimeName := "on the host"
	if ws.container {
		runtimeName = "in " + image
	}
	x.out.system(-1, "", "reading %s with ansible-inventory %s", what, runtimeName)
	var c *exec.Cmd
	cleanup := func() {}
	if kind == jobs.RuntimeHost {
		c = exec.Command(bin, args...)
		c.Dir = ws.dir
		if projectDir != "" {
			c.Dir = projectDir
		}
		c.Env = hostEnv()
		for k, v := range vars {
			c.Env = append(c.Env, k+"="+v)
		}
		for _, k := range slices.Sorted(maps.Keys(secretEnv)) {
			c.Env = append(c.Env, k+"="+secretEnv[k])
		}
	} else {
		envFile := ""
		if len(secretEnv) > 0 {
			var b strings.Builder
			for _, k := range slices.Sorted(maps.Keys(secretEnv)) {
				b.WriteString(k + "=" + secretEnv[k] + "\n")
			}
			if err := ws.write("env", []byte(b.String())); err != nil {
				return err
			}
			envFile = "env"
		}
		if c, cleanup, err = x.containerCommand(ws, containerRun{
			cli: cli, bin: bin, image: image, pull: nonEmpty(t.Pull, jobs.PullMissing), name: containerName(x.plan.ExecutionID, 0, 1),
			projectDir: projectDir, program: "ansible-inventory", args: args, vars: vars, envFile: envFile,
		}); err != nil {
			return err
		}
	}
	defer cleanup()
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	c.WaitDelay = 5 * time.Second
	out := &limitedBuffer{max: maxInventoryOutput}
	stderr := newLineWriter(x.out, -1, "", logstore.Stderr)
	errTail := &limitedBuffer{max: 1 << 20} // for hints
	c.Stdout, c.Stderr = out, io.MultiWriter(stderr, errTail)
	exit, runErr := x.runProcess(ctx, c, kind, cli, bin, containerName(x.plan.ExecutionID, 0, 1))
	stderr.Close()
	where := "on this worker"
	if ws.container {
		where = "in the image " + image
	}
	for _, h := range inventoryHints(t, projectDir, string(errTail.b), where) {
		x.out.system(-1, "", "%s", h)
	}
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case runErr != nil:
		return runErr
	case exit != 0:
		return fmt.Errorf("ansible-inventory exited with status %d", exit)
	case out.over:
		return fmt.Errorf("ansible-inventory printed more than %d MiB", maxInventoryOutput>>20)
	case !json.Valid(out.b):
		return errors.New("ansible-inventory didn't print JSON")
	}
	if err := x.rep.InventoryResult(x.rctx, out.b); err != nil {
		return fmt.Errorf("reporting the inventory: %w", err)
	}
	return nil
}

func nonEmpty(s, fallback string) string {
	if s == "" {
		return fallback
	}
	return s
}

// limitedBuffer keeps up to max bytes and notes whether more came.
type limitedBuffer struct {
	b    []byte
	max  int
	over bool
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	if len(l.b)+len(p) > l.max {
		l.over = true
		return len(p), nil
	}
	l.b = append(l.b, p...)
	return len(p), nil
}

var missingPluginRe = regexp.MustCompile(`Failed to load inventory plugin, skipping ([A-Za-z0-9_.]+)`)

// inventoryHints explains common problems in plain words: plugin configs an
// ansible-file inventory skips (D-029), and plugins whose collection isn't
// installed where the sync runs.
func inventoryHints(t *jobs.InventorySync, projectDir, stderr, where string) []string {
	var hints []string
	for _, m := range missingPluginRe.FindAllStringSubmatch(stderr, -1) {
		plugin := m[1]
		coll := plugin
		if parts := strings.Split(plugin, "."); len(parts) == 3 {
			coll = parts[0] + "." + parts[1]
		}
		hints = append(hints, fmt.Sprintf("the inventory plugin %s isn't available %s: install the %s collection there "+
			"(for an image: ansible-galaxy collection install -p /usr/share/ansible/collections %s), along with any Python packages it needs", plugin, where, coll, coll))
	}
	if t.Kind != store.InventoryAnsibleFile || projectDir == "" {
		return hints
	}
	for _, pc := range pluginConfigs(filepath.Join(projectDir, filepath.FromSlash(t.Path))) {
		rel, _ := filepath.Rel(projectDir, pc.path)
		hints = append(hints, fmt.Sprintf("skipped %s: it configures the inventory plugin %s, and ansible-file inventories only read static files. "+
			"To use it, make this an ansible-plugin inventory with plugin %s (the path can stay %s)", filepath.ToSlash(rel), pc.plugin, pc.plugin, t.Path))
	}
	return hints
}

type pluginConfig struct{ path, plugin string }

// pluginConfigs finds inventory plugin config files (YAML with a top-level
// plugin key) at path, a file or a directory.
func pluginConfigs(path string) []pluginConfig {
	var out []pluginConfig
	check := func(p string) {
		ext := strings.ToLower(filepath.Ext(p))
		if ext != ".yml" && ext != ".yaml" {
			return
		}
		b, err := os.ReadFile(p)
		if err != nil || len(b) > 1<<20 {
			return
		}
		var doc struct {
			Plugin string `yaml:"plugin"`
		}
		if yaml.Unmarshal(b, &doc) == nil && doc.Plugin != "" {
			out = append(out, pluginConfig{p, doc.Plugin})
		}
	}
	fi, err := os.Stat(path)
	if err != nil {
		return nil
	}
	if !fi.IsDir() {
		check(path)
		return out
	}
	_ = filepath.WalkDir(path, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() && (d.Name() == "group_vars" || d.Name() == "host_vars") {
			return filepath.SkipDir
		}
		if !d.IsDir() {
			check(p)
		}
		return nil
	})
	return out
}
