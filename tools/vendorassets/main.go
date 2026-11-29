// Command vendorassets downloads the third-party browser assets listed in
// internal/ui/static/vendor/ASSETS.json and verifies their SHA-256.
//
//	go run ./tools/vendorassets          # download, verify against recorded checksums
//	go run ./tools/vendorassets -record  # download and record checksums (new or upgraded assets)
//
// The files are committed and embedded in the binary (no CDN, no JS build
// step, D-006); TestVendoredAssets in internal/ui checks them on every test run.
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

const (
	staticDir    = "internal/ui/static"
	manifestPath = staticDir + "/vendor/ASSETS.json"
)

type asset struct {
	Path    string `json:"path"`
	Name    string `json:"name"`
	Version string `json:"version"`
	License string `json:"license"`
	URL     string `json:"url"`
	SHA256  string `json:"sha256"`
}

func main() {
	record := flag.Bool("record", false, "record checksums of downloaded files instead of requiring a match")
	flag.Parse()
	if err := run(*record); err != nil {
		fmt.Fprintln(os.Stderr, "vendorassets:", err)
		os.Exit(1)
	}
}

func run(record bool) error {
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		return fmt.Errorf("%w (run from the repository root)", err)
	}
	var assets []asset
	if err := json.Unmarshal(raw, &assets); err != nil {
		return err
	}
	client := &http.Client{Timeout: time.Minute}
	for i, a := range assets {
		body, err := fetch(client, a.URL)
		if err != nil {
			return fmt.Errorf("%s: %w", a.Path, err)
		}
		sum := sha256.Sum256(body)
		got := hex.EncodeToString(sum[:])
		switch {
		case record:
			assets[i].SHA256 = got
		case a.SHA256 == "":
			return fmt.Errorf("%s has no recorded checksum; run with -record after reviewing the source", a.Path)
		case a.SHA256 != got:
			return fmt.Errorf("%s: checksum mismatch: downloaded %s, recorded %s", a.Path, got, a.SHA256)
		}
		dst := filepath.Join(staticDir, a.Path)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(dst, body, 0o644); err != nil {
			return err
		}
		fmt.Printf("%-36s %s %s  %s\n", a.Path, a.Name, a.Version, got[:16])
	}
	if record {
		out, err := json.MarshalIndent(assets, "", "  ")
		if err != nil {
			return err
		}
		return os.WriteFile(manifestPath, append(out, '\n'), 0o644)
	}
	return nil
}

func fetch(c *http.Client, url string) ([]byte, error) {
	resp, err := c.Get(url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s: %s", url, resp.Status)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 10<<20))
}
