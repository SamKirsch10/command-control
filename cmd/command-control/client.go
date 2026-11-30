package main

// Client commands talk to a server's REST API (D-053). They target one
// server: `login` stores its URL and a token in cli.yaml, and the
// --server/--token flags and COMMAND_CONTROL_SERVER/COMMAND_CONTROL_TOKEN
// override it (D-094).

import (
	"bufio"
	"context"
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
	envCLIConfig = "COMMAND_CONTROL_CLI_CONFIG"
)

// cliConfig is the client's stored login (~/.config/command-control/cli.yaml).
type cliConfig struct {
	Server  string `yaml:"server"`
	Token   string `yaml:"token"`
	Project string `yaml:"project,omitempty"`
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
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	b, err := yaml.Marshal(c)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// clientFlags are the connection flags every client command takes.
type clientFlags struct {
	server, token, project, output string
}

func (f *clientFlags) bind(cmd *cobra.Command, withOutput bool) {
	cmd.PersistentFlags().StringVar(&f.server, "server", "", "server URL (env "+envServer+"; default from login)")
	cmd.PersistentFlags().StringVar(&f.token, "token", "", "API token (env "+envToken+"; default from login)")
	cmd.PersistentFlags().StringVarP(&f.project, "project", "p", "", "project (env "+envProject+"; default from `project use`)")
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
	s := &session{server: server, token: token, project: firstSet(f.project, os.Getenv(envProject), c.Project), output: f.output,
		http: &http.Client{Timeout: 60 * time.Second}}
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

// check returns the request's error, or the API's error for a non-2xx
// response.
func check(r apiResponse, body []byte, err error) error {
	if err != nil {
		return err
	}
	if c := r.StatusCode(); c < 200 || c > 299 {
		return apiError(c, body)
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
	var username, project string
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
			in := bufio.NewReader(cmd.InOrStdin())
			var token string
			if tokenStdin {
				line, err := in.ReadString('\n')
				if err != nil && line == "" {
					return errors.New("no token on stdin")
				}
				token = strings.TrimSpace(line)
			} else {
				if token, err = loginForToken(cmd, in, server, username, passwordStdin); err != nil {
					return err
				}
			}
			s := &session{server: server, token: token}
			s.http = &http.Client{Timeout: 30 * time.Second}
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
			}
			c.Server, c.Token = server, token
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
	return cmd
}

// loginForToken signs in like the web UI and creates an API token.
func loginForToken(cmd *cobra.Command, in *bufio.Reader, server, username string, passwordStdin bool) (string, error) {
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
	hc := &http.Client{Jar: jar, Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := hc.PostForm(server+"/login", url.Values{"username": {username}, "password": {password}})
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
	return &cobra.Command{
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
				s, err := (&clientFlags{server: c.Server, token: c.Token}).connect()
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
