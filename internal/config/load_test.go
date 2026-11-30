package config

import (
	"io/fs"
	"strings"
	"testing"

	"github.com/spf13/pflag"
)

type fakeEnv map[string]string

func (e fakeEnv) lookup(k string) (string, bool) { v, ok := e[k]; return v, ok }

type fakeFiles map[string]string

func (f fakeFiles) read(p string) ([]byte, error) {
	if v, ok := f[p]; ok {
		return []byte(v), nil
	}
	return nil, fs.ErrNotExist
}

func load(t *testing.T, env fakeEnv, files fakeFiles, args ...string) (*Result[Server], error) {
	t.Helper()
	flags := pflag.NewFlagSet("test", pflag.ContinueOnError)
	flags.String("config", "", "")
	BindFlags(flags, DefaultServer())
	if err := flags.Parse(args); err != nil {
		t.Fatalf("parse flags: %v", err)
	}
	path, _ := flags.GetString("config")
	return Load(DefaultServer(), Options{
		ConfigPath:  path,
		Flags:       flags,
		SearchPaths: []string{"./command-control.yaml"},
		LookupEnv:   env.lookup,
		ReadFile:    files.read,
	})
}

func TestDefaults(t *testing.T) {
	res, err := load(t, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.File != "" {
		t.Errorf("File = %q, want none", res.File)
	}
	if res.Config.HTTP.Listen != ":8080" || !res.Config.Database.AutoMigrate {
		t.Errorf("unexpected defaults: %+v", res.Config)
	}
	if got := res.Config.DatabaseDSN(); got != "sqlite://data/command-control.db" {
		t.Errorf("DatabaseDSN() = %q", got)
	}
	if res.Sources["http.listen"] != "default" {
		t.Errorf("source = %q", res.Sources["http.listen"])
	}
}

func TestPrecedence(t *testing.T) {
	files := fakeFiles{"./command-control.yaml": "http:\n  listen: \":1000\"\n  public_url: https://file\nlog:\n  level: debug\n"}
	env := fakeEnv{"COMMAND_CONTROL_HTTP_LISTEN": ":2000", "COMMAND_CONTROL_LOG_FORMAT": "text"}

	res, err := load(t, env, files, "--http-listen", ":3000")
	if err != nil {
		t.Fatal(err)
	}
	c := res.Config
	checks := []struct{ path, got, want, source string }{
		{"http.listen", c.HTTP.Listen, ":3000", "flag:--http-listen"},
		{"http.public_url", c.HTTP.PublicURL, "https://file", "file"},
		{"log.level", c.Log.Level, "debug", "file"},
		{"log.format", c.Log.Format, "text", "env:COMMAND_CONTROL_LOG_FORMAT"},
		{"data_dir", c.DataDir, "./data", "default"},
	}
	for _, ck := range checks {
		if ck.got != ck.want {
			t.Errorf("%s = %q, want %q", ck.path, ck.got, ck.want)
		}
		if res.Sources[ck.path] != ck.source {
			t.Errorf("%s source = %q, want %q", ck.path, res.Sources[ck.path], ck.source)
		}
	}
	if res.File != "./command-control.yaml" {
		t.Errorf("File = %q", res.File)
	}
}

func TestConfigPathResolution(t *testing.T) {
	files := fakeFiles{
		"/explicit.yaml":         "data_dir: /explicit\n",
		"/from-env.yaml":         "data_dir: /from-env\n",
		"./command-control.yaml": "data_dir: /searched\n",
	}
	res, err := load(t, fakeEnv{EnvConfigPath: "/from-env.yaml"}, files, "--config", "/explicit.yaml")
	if err != nil || res.Config.DataDir != "/explicit" {
		t.Fatalf("--config: got %+v, %v", res, err)
	}
	res, err = load(t, fakeEnv{EnvConfigPath: "/from-env.yaml"}, files)
	if err != nil || res.Config.DataDir != "/from-env" {
		t.Fatalf("env config: got %+v, %v", res, err)
	}
	res, err = load(t, nil, files)
	if err != nil || res.Config.DataDir != "/searched" {
		t.Fatalf("search path: got %+v, %v", res, err)
	}
	if _, err := load(t, nil, files, "--config", "/missing.yaml"); err == nil {
		t.Fatal("expected error for missing explicit config file")
	}
}

func TestUnknownKeyIsError(t *testing.T) {
	files := fakeFiles{"./command-control.yaml": "http:\n  lisen: \":1\"\n"}
	_, err := load(t, nil, files)
	if err == nil || !strings.Contains(err.Error(), "lisen") {
		t.Fatalf("expected unknown key error, got %v", err)
	}
}

func TestEmptyFile(t *testing.T) {
	res, err := load(t, nil, fakeFiles{"./command-control.yaml": ""})
	if err != nil {
		t.Fatal(err)
	}
	if res.Config.HTTP.Listen != ":8080" {
		t.Errorf("listen = %q", res.Config.HTTP.Listen)
	}
}

func TestSecretFileVariant(t *testing.T) {
	files := fakeFiles{"/run/secrets/dsn": "postgres://u:p@db/cc\n"}
	res, err := load(t, fakeEnv{"COMMAND_CONTROL_DATABASE_DSN_FILE": "/run/secrets/dsn"}, files)
	if err != nil {
		t.Fatal(err)
	}
	if res.Config.Database.DSN != "postgres://u:p@db/cc" {
		t.Errorf("dsn = %q", res.Config.Database.DSN)
	}
	if res.Sources["database.dsn"] != "env:COMMAND_CONTROL_DATABASE_DSN_FILE" {
		t.Errorf("source = %q", res.Sources["database.dsn"])
	}
	for _, e := range res.Entries() {
		if e.Path == "database.dsn" && e.Value != redacted {
			t.Errorf("secret not redacted: %q", e.Value)
		}
	}

	_, err = load(t, fakeEnv{
		"COMMAND_CONTROL_DATABASE_DSN":      "x",
		"COMMAND_CONTROL_DATABASE_DSN_FILE": "/run/secrets/dsn",
	}, files)
	if err == nil {
		t.Fatal("expected error when both forms are set")
	}
}

func TestBoolFlagWithoutValue(t *testing.T) {
	res, err := load(t, fakeEnv{"COMMAND_CONTROL_DATABASE_AUTO_MIGRATE": "false"}, nil, "--database-auto-migrate")
	if err != nil {
		t.Fatal(err)
	}
	if !res.Config.Database.AutoMigrate {
		t.Error("flag without value should set true")
	}
	if _, err := load(t, fakeEnv{"COMMAND_CONTROL_DATABASE_AUTO_MIGRATE": "nope"}, nil); err == nil {
		t.Error("expected invalid boolean error")
	}
}

func TestValidation(t *testing.T) {
	if _, err := load(t, fakeEnv{"COMMAND_CONTROL_LOG_LEVEL": "loud"}, nil); err == nil {
		t.Error("expected invalid log level error")
	}
	if _, err := load(t, nil, nil, "--http-tls-cert-file", "/c.pem"); err == nil {
		t.Error("expected error for cert without key")
	}
}

func TestAuthDurations(t *testing.T) {
	res, err := load(t, fakeEnv{"COMMAND_CONTROL_AUTH_SESSION_TTL": "30m"}, nil, "--auth-session-max-age", "2h")
	if err != nil {
		t.Fatal(err)
	}
	if res.Config.Auth.SessionTTL.String() != "30m0s" || res.Config.Auth.SessionMaxAge.String() != "2h0m0s" {
		t.Fatalf("auth = %+v", res.Config.Auth)
	}
	if _, err := load(t, fakeEnv{"COMMAND_CONTROL_AUTH_SESSION_TTL": "8h"}, nil, "--auth-session-max-age", "1h"); err == nil {
		t.Fatal("max age shorter than ttl accepted")
	}
	if _, err := load(t, fakeEnv{"COMMAND_CONTROL_AUTH_SESSION_TTL": "soon"}, nil); err == nil {
		t.Fatal("invalid duration accepted")
	}
	if c := DefaultServer(); c.SecureCookies() {
		t.Error("plain HTTP defaults must not set Secure cookies")
	}
	c := DefaultServer()
	c.HTTP.PublicURL = "HTTPS://cc.example.com"
	if !c.SecureCookies() {
		t.Error("https public_url should set Secure cookies")
	}
}

func TestWorkerLabels(t *testing.T) {
	files := fakeFiles{"./w.yaml": "labels:\n  zone: dmz\n  tier: edge\ncapacity: 2\n"}
	res, err := Load(DefaultWorker(), Options{
		SearchPaths: []string{"./w.yaml"},
		LookupEnv:   fakeEnv{"COMMAND_CONTROL_CAPACITY": "8"}.lookup,
		ReadFile:    files.read,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Config.Labels["zone"] != "dmz" || res.Config.Capacity != 8 {
		t.Errorf("got %+v", res.Config)
	}

	res, err = Load(DefaultWorker(), Options{
		SearchPaths: []string{},
		LookupEnv:   fakeEnv{"COMMAND_CONTROL_LABELS": "zone=dc1, rack=a"}.lookup,
		ReadFile:    files.read,
	})
	if err != nil {
		t.Fatal(err)
	}
	var labels string
	for _, e := range res.Entries() {
		if e.Path == "labels" {
			labels = e.Value
		}
	}
	if labels != "rack=a,zone=dc1" {
		t.Errorf("labels entry = %q", labels)
	}
}

// join_token is a secret, but COMMAND_CONTROL_JOIN_TOKEN_FILE is the
// join_token_file setting's own variable, not join_token's _FILE variant.
func TestSecretFileVariantYieldsToASetting(t *testing.T) {
	flags := pflag.NewFlagSet("test", pflag.ContinueOnError)
	BindFlags(flags, DefaultWorker())
	res, err := Load(DefaultWorker(), Options{
		Flags: flags, SearchPaths: []string{"./command-control.yaml"},
		LookupEnv: fakeEnv{"COMMAND_CONTROL_JOIN_TOKEN_FILE": "/run/secrets/token"}.lookup,
		ReadFile:  fakeFiles{}.read,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Config.JoinTokenFile != "/run/secrets/token" || res.Config.JoinToken != "" {
		t.Fatalf("join_token_file = %q, join_token = %q", res.Config.JoinTokenFile, res.Config.JoinToken)
	}
}

func TestWorkerLabelIsReserved(t *testing.T) {
	w := DefaultWorker()
	w.Labels = map[string]string{"worker": "other"}
	if err := w.Validate(); err == nil || !strings.Contains(err.Error(), "reserved") {
		t.Fatalf("err = %v", err)
	}
}
