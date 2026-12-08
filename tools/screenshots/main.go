// Command screenshots takes the documentation's screenshots of the web UI.
//
// It starts bin/command-control standalone with a fresh data directory, a few
// in-process SSH servers as target nodes, and demo data created through the
// API (a project with members, an inventory, jobs, triggers and finished
// runs). Then it drives a Chrome-family browser through the pages and saves
// PNGs into docs/images. Run it with `make screenshots`.
//
// With -serve it stops after seeding and keeps the server running, for a
// demo or to look around.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/samkirsch10/command-control/internal/executor/ssh/sshtest"
	"github.com/samkirsch10/command-control/pkg/client"
)

const (
	adminPassword = "demo-admin-password"
	// demoTimezone is the admin's time zone and the browser's, so pages
	// look the same whichever machine takes them.
	demoTimezone = "America/New_York"
	project      = "web-shop"
)

func main() {
	bin := flag.String("bin", "bin/command-control", "the command-control binary to run")
	out := flag.String("out", "docs/images", "directory for the screenshots")
	browser := flag.String("browser", os.Getenv("CHROME_PATH"), "Chrome-family browser to drive (default: the first one found)")
	only := flag.String("only", "", "take only the screenshots whose names contain this")
	theme := flag.String("theme", "both", "color schemes to capture: both, light or dark")
	serve := flag.Bool("serve", false, "seed the demo data, print the URL and keep serving until interrupted")
	flag.Parse()
	log.SetFlags(0)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if *theme != "both" && *theme != "light" && *theme != "dark" {
		log.Fatalf("-theme must be both, light or dark")
	}
	if err := run(ctx, *bin, *out, *browser, *only, *theme, *serve); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context, bin, out, browser, only, theme string, serve bool) error {
	nodes, err := startNodes()
	if err != nil {
		return err
	}
	defer func() {
		for _, n := range nodes {
			n.Close()
		}
	}()

	base, cleanup, err := startServer(ctx, bin)
	if err != nil {
		return err
	}
	defer cleanup()

	log.Printf("seeding demo data at %s", base)
	runs, err := seed(ctx, base, nodes)
	if err != nil {
		return fmt.Errorf("seeding: %w", err)
	}
	if serve {
		log.Printf("ready: %s (admin / %s); Ctrl-C stops it", base, adminPassword)
		<-ctx.Done()
		return nil
	}

	if browser == "" {
		if browser = findBrowser(); browser == "" {
			return errors.New("no Chrome, Chromium, Brave or Edge found; set CHROME_PATH or -browser")
		}
	}
	if err := os.MkdirAll(out, 0o755); err != nil {
		return err
	}
	return capture(ctx, browser, base, out, only, theme, runs)
}

// startNodes starts the SSH servers that stand in for the demo's nodes.
func startNodes() ([]*sshtest.Server, error) {
	var nodes []*sshtest.Server
	for range 4 {
		n, err := sshtest.New()
		if err != nil {
			return nil, err
		}
		nodes = append(nodes, n)
	}
	return nodes, nil
}

// startServer runs standalone on a free port and waits until it's ready.
func startServer(ctx context.Context, bin string) (string, func(), error) {
	if _, err := os.Stat(bin); err != nil {
		return "", nil, fmt.Errorf("%s: %w (run make build first)", bin, err)
	}
	dataDir, err := os.MkdirTemp("", "cc-screenshots-")
	if err != nil {
		return "", nil, err
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", nil, err
	}
	addr := ln.Addr().String()
	ln.Close()

	cmd := exec.CommandContext(ctx, bin, "standalone", "--data-dir", dataDir, "--http-listen", addr, "--grpc-listen", "",
		"--auth-bootstrap-admin-password", adminPassword, "--log-level", "warn", "--log-format", "text")
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	if err := cmd.Start(); err != nil {
		return "", nil, err
	}
	cleanup := func() {
		_ = cmd.Process.Signal(os.Interrupt)
		done := make(chan struct{})
		go func() { _ = cmd.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			_ = cmd.Process.Kill()
		}
		os.RemoveAll(dataDir)
	}
	base := "http://" + addr
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		if resp, err := http.Get(base + "/readyz"); err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return base, cleanup, nil
			}
		}
	}
	cleanup()
	return "", nil, errors.New("the server didn't become ready")
}

// apiClient signs in as the admin and returns an API client with a token.
func apiClient(ctx context.Context, base string) (*client.ClientWithResponses, error) {
	jar, _ := cookiejar.New(nil)
	hc := &http.Client{Jar: jar, Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := hc.PostForm(base+"/login", url.Values{"username": {"admin"}, "password": {adminPassword}})
	if err != nil {
		return nil, err
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther && resp.StatusCode != http.StatusFound {
		return nil, fmt.Errorf("signing in: %s", resp.Status)
	}
	session, err := client.NewClientWithResponses(base+"/api/v1", client.WithHTTPClient(hc))
	if err != nil {
		return nil, err
	}
	tok, err := session.CreateMyTokenWithResponse(ctx, client.CreateMyTokenJSONRequestBody{Name: "screenshots"})
	if err != nil {
		return nil, err
	}
	if tok.JSON201 == nil {
		return nil, fmt.Errorf("creating a token: %s", tok.Body)
	}
	return client.NewClientWithResponses(base+"/api/v1", client.WithRequestEditorFn(func(_ context.Context, r *http.Request) error {
		r.Header.Set("Authorization", "Bearer "+tok.JSON201.Secret)
		return nil
	}))
}

// browserPaths are where Chrome-family browsers usually live.
var browserPaths = map[string][]string{
	"darwin": {
		"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
		"/Applications/Chromium.app/Contents/MacOS/Chromium",
		"/Applications/Brave Browser.app/Contents/MacOS/Brave Browser",
		"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
	},
	"linux": {"google-chrome", "google-chrome-stable", "chromium", "chromium-browser", "brave-browser", "microsoft-edge"},
}

func findBrowser() string {
	for _, p := range browserPaths[runtime.GOOS] {
		if strings.Contains(p, "/") {
			if _, err := os.Stat(p); err == nil {
				return p
			}
		} else if path, err := exec.LookPath(p); err == nil {
			return path
		}
	}
	return ""
}

func check(what string, status int, body []byte, err error) error {
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	if status >= 300 {
		return fmt.Errorf("%s: %d %s", what, status, strings.TrimSpace(string(body)))
	}
	return nil
}

func ptr[T any](v T) *T { return &v }

func absPath(p string) string {
	a, err := filepath.Abs(p)
	if err != nil {
		return p
	}
	return a
}
