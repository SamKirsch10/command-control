package main

// Client commands talk to a server's REST API (D-053). They target one
// server: `login` stores its URL and a token in cli.yaml, and the
// --server/--token flags and COMMAND_CONTROL_SERVER/COMMAND_CONTROL_TOKEN
// override it (D-094).

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"
	"gopkg.in/yaml.v3"

	"github.com/samkirsch10/command-control/pkg/client"
)

// Client settings from the environment.
const (
	envServer    = "COMMAND_CONTROL_SERVER"
	envToken     = "COMMAND_CONTROL_TOKEN"
	envProject   = "COMMAND_CONTROL_PROJECT"
	envCACert    = "COMMAND_CONTROL_CA_CERT"
	envCLIConfig = "COMMAND_CONTROL_CLI_CONFIG"
)

// cliConfig is the client's stored login (~/.config/command-control/cli.yaml).
type cliConfig struct {
	Server  string `yaml:"server"`
	Token   string `yaml:"token"`
	Project string `yaml:"project,omitempty"`
	CACert  string `yaml:"ca_cert,omitempty"`
}

func cliConfigPath() (string, error) {
	if p := os.Getenv(envCLIConfig); p != "" {
		return p, nil
	}
	dir := os.Getenv("XDG_CONFIG_HOME")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "command-control", "cli.yaml"), nil
}

func readCLIConfig() (cliConfig, string, error) {
	var c cliConfig
	path, err := cliConfigPath()
	if err != nil {
		return c, "", err
	}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return c, path, nil
	}
	if err != nil {
		return c, path, err
	}
	if err := yaml.Unmarshal(b, &c); err != nil {
		return c, path, fmt.Errorf("%s: %w", path, err)
	}
	return c, path, nil
}

// writeCLIConfig saves the login; the file holds a token, so it is 0600.
func writeCLIConfig(path string, c cliConfig) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	b, err := yaml.Marshal(c)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".cli-*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	cleanup := func() {
		_ = f.Close()
		_ = os.Remove(tmp)
	}
	if err := f.Chmod(0o600); err != nil {
		cleanup()
		return err
	}
	if _, err := f.Write(b); err != nil {
		cleanup()
		return err
	}
	if err := f.Sync(); err != nil {
		cleanup()
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// clientFlags are the connection flags every client command takes.
type clientFlags struct {
	server, token, project, caCert, output string
}

func (f *clientFlags) bind(cmd *cobra.Command, withOutput bool) {
	cmd.PersistentFlags().StringVar(&f.server, "server", "", "server URL (env "+envServer+"; default from login)")
	cmd.PersistentFlags().StringVar(&f.token, "token", "", "API token (env "+envToken+"; default from login)")
	cmd.PersistentFlags().StringVarP(&f.project, "project", "p", "", "project (env "+envProject+"; default from `project use`)")
	cmd.PersistentFlags().StringVar(&f.caCert, "ca-cert", "", "CA certificate PEM file (env "+envCACert+"; default from login)")
	if withOutput {
		cmd.PersistentFlags().StringVarP(&f.output, "output", "o", "table", "output format: table, json or yaml")
	}
}

// session is a resolved connection to a server.
type session struct {
	server  string // base URL, without a trailing slash
	token   string
	project string
	output  string
	api     *client.ClientWithResponses
	http    *http.Client
}

func normalizeServer(s string) (string, error) {
	s = strings.TrimRight(strings.TrimSpace(s), "/")
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", fmt.Errorf("server must be a URL such as https://cc.example.com, not %q", s)
	}
	return s, nil
}

func firstSet(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func newHTTPClient(timeout time.Duration, caCertPath string) (*http.Client, error) {
	hc := &http.Client{Timeout: timeout}
	if caCertPath == "" {
		return hc, nil
	}
	pemBytes, err := os.ReadFile(caCertPath)
	if err != nil {
		return nil, fmt.Errorf("read CA certificate %s: %w", caCertPath, err)
	}
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	if !pool.AppendCertsFromPEM(pemBytes) {
		return nil, fmt.Errorf("no valid PEM certificates in %s", caCertPath)
	}
	var tr *http.Transport
	if base, ok := http.DefaultTransport.(*http.Transport); ok && base != nil {
		tr = base.Clone()
	} else {
		tr = &http.Transport{}
	}
	tr.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: pool}
	hc.Transport = tr
	return hc, nil
}

// connect resolves flags, environment and cli.yaml, in that order.
func (f *clientFlags) connect() (*session, error) {
	c, _, err := readCLIConfig()
	if err != nil {
		return nil, err
	}
	server := firstSet(f.server, os.Getenv(envServer), c.Server)
	token := firstSet(f.token, os.Getenv(envToken), c.Token)
	if server == "" || token == "" {
		return nil, errors.New("not logged in: run `command-control login <server URL>`, or set " + envServer + " and " + envToken)
	}
	server, err = normalizeServer(server)
	if err != nil {
		return nil, err
	}
	switch f.output {
	case "", "table", "json", "yaml":
	default:
		return nil, fmt.Errorf("--output must be table, json or yaml, not %q", f.output)
	}
	caCert := firstSet(f.caCert, os.Getenv(envCACert), c.CACert)
	hc, err := newHTTPClient(60*time.Second, caCert)
	if err != nil {
		return nil, err
	}
	s := &session{server: server, token: token, project: firstSet(f.project, os.Getenv(envProject), c.Project), output: f.output,
		http: hc}
	s.api, err = client.NewClientWithResponses(server+"/api/v1", client.WithHTTPClient(s.http),
		client.WithRequestEditorFn(func(_ context.Context, r *http.Request) error {
			r.Header.Set("Authorization", "Bearer "+token)
			return nil
		}))
	return s, err
}

func (s *session) needProject() (string, error) {
	if s.project == "" {
		return "", errors.New("no project: pass -p <project>, set " + envProject + ", or run `command-control project use <project>`")
	}
	return s.project, nil
}

// webURL links to a page of the web UI.
func (s *session) webURL(path string) string { return s.server + path }

// apiError turns an API error response into an error. The envelope is
// {"error": {code, message, details[]}} (API-6).
func apiError(code int, body []byte) error {
	var env struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
			Details []struct {
				Field   string `json:"field"`
				Message string `json:"message"`
			} `json:"details"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &env) != nil || env.Error.Message == "" {
		msg := strings.TrimSpace(string(body))
		if len(msg) > 200 {
			msg = msg[:200]
		}
		return fmt.Errorf("server answered %d: %s", code, msg)
	}
	var b strings.Builder
	b.WriteString(env.Error.Message)
	for _, d := range env.Error.Details {
		b.WriteString("\n  ")
		if d.Field != "" {
			b.WriteString(d.Field + ": ")
		}
		b.WriteString(d.Message)
	}
	if code == http.StatusUnauthorized {
		b.WriteString("\n(log in again with `command-control login`)")
	}
	return errors.New(b.String())
}

type apiResponse interface{ StatusCode() int }

// check returns the request's error, the API's error for a non-2xx
// response, or an error if a 2xx response lacks its expected JSON payload.
func check(r apiResponse, body []byte, err error) error {
	if err != nil {
		return err
	}
	rv := reflect.ValueOf(r)
	if r == nil || (rv.Kind() == reflect.Pointer && rv.IsNil()) {
		return errors.New("empty response from server")
	}
	if c := r.StatusCode(); c < 200 || c > 299 {
		return apiError(c, body)
	}
	if rv.Kind() == reflect.Pointer {
		el := rv.Elem()
		for _, name := range []string{"JSON200", "JSON201"} {
			if f := el.FieldByName(name); f.IsValid() && f.Kind() == reflect.Pointer && f.IsNil() {
				msg := strings.TrimSpace(string(body))
				if len(msg) > 200 {
					msg = msg[:200]
				}
				return fmt.Errorf("unexpected server response (%d): expected JSON body, got %q", r.StatusCode(), msg)
			}
		}
	}
	return nil
}

// render prints v as JSON or YAML, or as a table with fn.
func (s *session) render(w io.Writer, v any, table func(tw *tabwriter.Writer)) error {
	switch s.output {
	case "json":
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(v)
	case "yaml":
		// Through JSON, so the keys are the API's.
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		var doc any
		if err := json.Unmarshal(b, &doc); err != nil {
			return err
		}
		enc := yaml.NewEncoder(w)
		enc.SetIndent(2)
		if err := enc.Encode(doc); err != nil {
			return err
		}
		return enc.Close()
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	table(tw)
	return tw.Flush()
}

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}

func ago(t *time.Time) string {
	if t == nil {
		return "-"
	}
	return t.Local().Format("2006-01-02 15:04:05")
}

// exitError ends the process with a code and no "Error:" prefix (for
// example a followed execution that didn't succeed).
type exitError struct {
	code int
	msg  string
}

func (e *exitError) Error() string { return e.msg }

// --- login, logout, whoami

func newLoginCmd() *cobra.Command {
	var username, project, caCertFlag string
	var tokenStdin, passwordStdin bool
	cmd := &cobra.Command{
		Use:   "login <server URL>",
		Short: "Sign in to a server and store an API token for the client commands",
		Long: "Sign in with your username and password; login creates an API token named after\n" +
			"this machine and stores it with the server URL in ~/.config/command-control/cli.yaml\n" +
			"(" + envCLIConfig + " overrides the path). With --token-stdin it stores a token\n" +
			"you created yourself instead.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			server, err := normalizeServer(args[0])
			if err != nil {
				return err
			}
			c, path, err := readCLIConfig()
			if err != nil {
				return err
			}
			storedCA := ""
			if c.Server == server {
				storedCA = c.CACert
			}
			caCert := firstSet(caCertFlag, os.Getenv(envCACert), storedCA)
			in := bufio.NewReader(cmd.InOrStdin())
			var token string
			if tokenStdin {
				line, err := in.ReadString('\n')
				if err != nil && line == "" {
					return errors.New("no token on stdin")
				}
				token = strings.TrimSpace(line)
			} else {
				if token, err = loginForToken(cmd, in, server, username, caCert, passwordStdin); err != nil {
					return err
				}
			}
			hc, err := newHTTPClient(30*time.Second, caCert)
			if err != nil {
				return err
			}
			s := &session{server: server, token: token, http: hc}
			s.api, err = client.NewClientWithResponses(server+"/api/v1", client.WithHTTPClient(s.http),
				client.WithRequestEditorFn(func(_ context.Context, r *http.Request) error {
					r.Header.Set("Authorization", "Bearer "+token)
					return nil
				}))
			if err != nil {
				return err
			}
			me, err := s.api.GetMeWithResponse(cmd.Context())
			if err := check(me, bodyOf(me), err); err != nil {
				return err
			}
			if c.Server != server {
				c.Project = "" // a project of another server
				c.CACert = ""
			}
			c.Server, c.Token = server, token
			if caCert != "" {
				c.CACert = caCert
			}
			if project != "" {
				c.Project = project
			}
			if err := writeCLIConfig(path, c); err != nil {
				return err
			}
			printf(cmd, "Logged in to %s as %s.\n", server, me.JSON200.User.Username)
			if c.Project != "" {
				printf(cmd, "Default project: %s\n", c.Project)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&username, "username", "", "username (default: ask)")
	cmd.Flags().BoolVar(&passwordStdin, "password-stdin", false, "read the password from the first line of stdin")
	cmd.Flags().BoolVar(&tokenStdin, "token-stdin", false, "store an existing API token read from stdin instead of signing in")
	cmd.Flags().StringVarP(&project, "project", "p", "", "also set the default project")
	cmd.Flags().StringVar(&caCertFlag, "ca-cert", "", "CA certificate PEM file (env "+envCACert+")")
	return cmd
}

// loginForToken signs in like the web UI and creates an API token.
func loginForToken(cmd *cobra.Command, in *bufio.Reader, server, username, caCert string, passwordStdin bool) (string, error) {
	out := cmd.ErrOrStderr()
	if username == "" {
		fmt.Fprint(out, "Username: ")
		line, err := in.ReadString('\n')
		if err != nil && line == "" {
			return "", errors.New("no username")
		}
		username = strings.TrimSpace(line)
	}
	var password string
	if f, ok := cmd.InOrStdin().(*os.File); ok && !passwordStdin && term.IsTerminal(int(f.Fd())) {
		fmt.Fprint(out, "Password: ")
		b, err := term.ReadPassword(int(f.Fd()))
		fmt.Fprintln(out)
		if err != nil {
			return "", err
		}
		password = string(b)
	} else {
		line, err := in.ReadString('\n')
		if err != nil && line == "" {
			return "", errors.New("no password on stdin")
		}
		password = strings.TrimRight(line, "\r\n")
	}

	jar, _ := cookiejar.New(nil)
	hc, err := newHTTPClient(30*time.Second, caCert)
	if err != nil {
		return "", err
	}
	hc.Jar = jar
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	form := url.Values{"username": {username}, "password": {password}}
	req, err := http.NewRequestWithContext(cmd.Context(), http.MethodPost, server+"/login", strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := hc.Do(req)
	if err != nil {
		return "", err
	}
	resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusSeeOther, http.StatusFound:
	case http.StatusUnauthorized:
		return "", errors.New("incorrect username or password")
	case http.StatusTooManyRequests:
		return "", errors.New("too many failed sign-ins; try again in a few minutes")
	default:
		return "", fmt.Errorf("signing in failed: the server answered %d (is %s a command-control server?)", resp.StatusCode, server)
	}
	host, _ := os.Hostname()
	name := fmt.Sprintf("cli %s %s", host, time.Now().Format("2006-01-02 15:04"))
	if len(name) > 64 {
		name = name[:64]
	}
	api, err := client.NewClientWithResponses(server+"/api/v1", client.WithHTTPClient(hc))
	if err != nil {
		return "", err
	}
	tok, err := api.CreateMyTokenWithResponse(cmd.Context(), client.CreateMyTokenJSONRequestBody{Name: name})
	if err := check(tok, bodyOf(tok), err); err != nil {
		return "", fmt.Errorf("creating an API token: %w", err)
	}
	return tok.JSON201.Secret, nil
}

func newLogoutCmd() *cobra.Command {
	var caCertFlag string
	cmd := &cobra.Command{
		Use:   "logout",
		Short: "Delete the stored API token, on the server and locally",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, path, err := readCLIConfig()
			if err != nil {
				return err
			}
			if c.Token == "" {
				printf(cmd, "Not logged in.\n")
				return nil
			}
			// Tokens are cmdctl_<id>_<secret>; the id deletes it.
			if parts := strings.SplitN(c.Token, "_", 3); len(parts) == 3 && parts[0] == "cmdctl" && c.Server != "" {
				caCert := firstSet(caCertFlag, os.Getenv(envCACert), c.CACert)
				s, err := (&clientFlags{server: c.Server, token: c.Token, caCert: caCert}).connect()
				if err == nil {
					r, err := s.api.DeleteMyTokenWithResponse(cmd.Context(), parts[1])
					if err := check(r, bodyOf(r), err); err != nil {
						fmt.Fprintf(cmd.ErrOrStderr(), "warning: couldn't delete the token on the server: %v\n", err)
					}
				}
			}
			c.Token = ""
			if err := writeCLIConfig(path, c); err != nil {
				return err
			}
			printf(cmd, "Logged out of %s.\n", c.Server)
			return nil
		},
	}
	cmd.Flags().StringVar(&caCertFlag, "ca-cert", "", "CA certificate PEM file (env "+envCACert+"; default from login)")
	return cmd
}

func newWhoamiCmd() *cobra.Command {
	var f clientFlags
	cmd := &cobra.Command{
		Use:   "whoami",
		Short: "Show who the client commands act as, on which server",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			s, err := f.connect()
			if err != nil {
				return err
			}
			me, err := s.api.GetMeWithResponse(cmd.Context())
			if err := check(me, bodyOf(me), err); err != nil {
				return err
			}
			return s.render(cmd.OutOrStdout(), me.JSON200, func(tw *tabwriter.Writer) {
				admin := ""
				if me.JSON200.User.IsAdmin {
					admin = " (admin)"
				}
				fmt.Fprintf(tw, "User:\t%s%s\n", me.JSON200.User.Username, admin)
				fmt.Fprintf(tw, "Server:\t%s\n", s.server)
				fmt.Fprintf(tw, "Project:\t%s\n", firstSet(s.project, "-"))
			})
		},
	}
	f.bind(cmd, true)
	return cmd
}

// bodyOf returns a generated response's raw body (its Body field).
func bodyOf(r any) []byte {
	v := reflect.ValueOf(r)
	if v.Kind() == reflect.Pointer && !v.IsNil() {
		if f := v.Elem().FieldByName("Body"); f.IsValid() {
			if b, ok := f.Interface().([]byte); ok {
				return b
			}
		}
	}
	return nil
}
