package main

import (
	"bytes"
	"context"
	"fmt"
	"image/png"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/HugoSmits86/nativewebp"
	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/chromedp"
	"golang.org/x/sync/errgroup"
)

// Screenshots are taken at this CSS size, at twice the pixel density so
// they're sharp on high-resolution screens.
const (
	viewWidth  = 1280
	viewHeight = 800
	pixelScale = 2
)

// shot is one screenshot.
type shot struct {
	name string // file name without .png
	path string
	// height overrides viewHeight, for pages that need more room.
	height int64
	// ready is a JavaScript expression that is true once the page is ready
	// to be captured; empty waits for the document only.
	ready string
}

func shots(runs demoRuns) []shot {
	p := "/projects/" + project
	job := func(name string) string { return p + "/jobs/" + url.PathEscape(name) }
	return []shot{
		{name: "home", path: "/", height: 560},
		{name: "project-jobs", path: p},
		{name: "job", path: job("Deploy web app"), height: 1100},
		{name: "job-run", path: job("Deploy web app") + "/run", height: 720},
		{name: "job-editor", path: job("Deploy web app") + "/edit", height: 1000},
		{name: "execution", path: p + "/executions/" + runs.Deploy, height: 1000, ready: logReady},
		{name: "execution-failed", path: p + "/executions/" + runs.Failed, height: 900, ready: logReady},
		{name: "executions", path: p + "/executions"},
		{name: "run-command", path: p + "/run-command", height: 760},
		{name: "inventory", path: p + "/inventories/Production", height: 760},
		{name: "schedule", path: p + "/schedules/" + url.PathEscape("Nightly backup")},
		{name: "webhook", path: p + "/webhooks/" + url.PathEscape("Deploy on release"), height: 1000},
		{name: "members", path: p + "/members", height: 960},
		{name: "settings", path: "/admin/settings", height: 1100},
		{name: "account", path: "/account", height: 900},
		{name: "users", path: "/admin/users", height: 1000},
		{name: "audit-log", path: "/admin/audit"},
		{name: "workers", path: "/admin/workers", height: 760},
	}
}

// logReady waits for the live log to have replayed the stored output.
const logReady = `document.querySelector("#log") && document.querySelector("#log").textContent.trim().length > 0`

func capture(ctx context.Context, browser, base, out, only, theme string, runs demoRuns) error {
	opts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.ExecPath(browser),
		chromedp.WindowSize(viewWidth, viewHeight),
		chromedp.Flag("hide-scrollbars", true),
	)
	actx, cancel := chromedp.NewExecAllocator(ctx, opts...)
	defer cancel()
	bctx, cancel := chromedp.NewContext(actx)
	defer cancel()

	// Sign in through the form.
	err := chromedp.Do(bctx,
		browserTimezone(demoTimezone),
		chromedp.Navigate(base+"/login"),
		chromedp.WaitVisible("#username"),
		chromedp.SendKeys("#username", "admin"),
		chromedp.SendKeys("#password", adminPassword),
		chromedp.Submit("#password"),
		chromedp.WaitVisible(".topbar"),
	)
	if err != nil {
		return fmt.Errorf("signing in with %s: %w", browser, err)
	}

	themes := []string{"light", "dark"}
	if theme != "both" {
		themes = []string{theme}
	}
	// Pages are captured one at a time; encoding runs alongside.
	var enc errgroup.Group
	enc.SetLimit(runtime.NumCPU())
	taken := 0
	for _, th := range themes {
		if err := chromedp.Do(bctx, colorScheme(th)); err != nil {
			return err
		}
		for _, s := range shots(runs) {
			if only != "" && !strings.Contains(s.name, only) {
				continue
			}
			png, err := take(bctx, base, s, disguise(base, runs.Ports))
			if err != nil {
				return fmt.Errorf("%s (%s): %w", s.name, th, err)
			}
			file := filepath.Join(out, imageName(s.name, th))
			enc.Go(func() error { return writeWebP(file, png) })
			taken++
		}
	}
	if err := enc.Wait(); err != nil {
		return err
	}
	log.Printf("saved %d screenshots in %s", taken, absPath(out))
	return nil
}

// imageName is a screenshot's file: <name>.webp in the light theme,
// <name>-dark.webp in the dark one. The docs show the one matching the
// reader's theme (D-106).
func imageName(name, theme string) string {
	if theme == "dark" {
		return name + "-dark.webp"
	}
	return name + ".webp"
}

// writeWebP re-encodes a PNG screenshot as lossless WebP, which is about
// half the size.
func writeWebP(file string, data []byte) error {
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return err
	}
	var buf bytes.Buffer
	if err := nativewebp.Encode(&buf, img, &nativewebp.Options{CompressionLevel: nativewebp.BestCompression}); err != nil {
		return fmt.Errorf("encoding %s: %w", filepath.Base(file), err)
	}
	return os.WriteFile(file, buf.Bytes(), 0o644)
}

// take loads a page and returns a PNG screenshot of it.
func take(ctx context.Context, base string, s shot, polish string) ([]byte, error) {
	height := s.height
	if height == 0 {
		height = viewHeight
	}
	tctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	err := chromedp.Do(tctx,
		chromedp.EmulateViewport(viewWidth, height, chromedp.EmulateScale(pixelScale)),
		chromedp.Navigate(base+s.path),
		chromedp.WaitReady("body"),
	)
	if err != nil {
		return nil, err
	}
	if s.ready != "" {
		if _, err := chromedp.Run(tctx, chromedp.Poll[bool](s.ready)); err != nil {
			return nil, fmt.Errorf("waiting for the page: %w", err)
		}
	}
	// Let htmx swaps and fonts settle, then disguise local addresses.
	if err := chromedp.Do(tctx, chromedp.Sleep(400*time.Millisecond)); err != nil {
		return nil, err
	}
	if _, err := chromedp.Run(tctx, chromedp.Evaluate[bool](polish)); err != nil {
		return nil, fmt.Errorf("disguising addresses: %w", err)
	}
	return chromedp.Run(tctx, chromedp.CaptureScreenshot()) // the viewport: s.height bounds tall pages
}

// colorScheme makes pages render with prefers-color-scheme set to theme.
func colorScheme(theme string) chromedp.Action[chromedp.Void] {
	return func(ctx context.Context, t *chromedp.Target) (chromedp.Void, error) {
		_, err := cdp.Call(ctx, t, emulation.SetEmulatedMedia, emulation.SetEmulatedMediaParams{
			Features: []*emulation.MediaFeature{{Name: "prefers-color-scheme", Value: theme}},
		})
		return chromedp.Void{}, err
	}
}

// browserTimezone makes the browser report zone as its own time zone.
func browserTimezone(zone string) chromedp.Action[chromedp.Void] {
	return func(ctx context.Context, t *chromedp.Target) (chromedp.Void, error) {
		_, err := cdp.Call(ctx, t, emulation.SetTimezoneOverride, emulation.SetTimezoneOverrideParams{TimezoneID: zone})
		return chromedp.Void{}, err
	}
}

// disguise returns a script that replaces, in the page's text only, the
// throwaway server's address with an example one, and each node's
// 127.0.0.1 and random SSH port with a plausible private address and 22.
// The demo data itself is unchanged.
func disguise(base string, ports []int) string {
	var pairs []string
	for i, p := range ports {
		pairs = append(pairs, fmt.Sprintf(`["%d", "10.0.1.%d"]`, p, 21+i))
	}
	return fmt.Sprintf(`(() => {
  const base = %q, nodes = [%s];
  const texts = root => {
    const out = [], w = document.createTreeWalker(root, NodeFilter.SHOW_TEXT);
    while (w.nextNode()) out.push(w.currentNode);
    return out;
  };
  for (const tr of document.querySelectorAll("tr")) {
    for (const [port, ip] of nodes) {
      if (!tr.textContent.includes(port)) continue;
      for (const t of texts(tr)) {
        t.nodeValue = t.nodeValue.replaceAll("127.0.0.1", ip).replaceAll(port, "22");
      }
    }
  }
  for (const t of texts(document.body)) {
    if (t.nodeValue.includes(base)) t.nodeValue = t.nodeValue.replaceAll(base, "https://cc.example.com");
  }
  return true;
})()`, base, strings.Join(pairs, ", "))
}
