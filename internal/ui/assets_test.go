package ui

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"testing"
)

// TestVendoredAssets checks that every third-party file embedded in the UI
// matches the checksum recorded in static/vendor/ASSETS.json, so vendored
// code can't change without the manifest (and review) changing too.
func TestVendoredAssets(t *testing.T) {
	raw, err := fs.ReadFile(staticFiles, "static/vendor/ASSETS.json")
	if err != nil {
		t.Fatal(err)
	}
	var assets []struct{ Path, Name, Version, URL, SHA256 string }
	if err := json.Unmarshal(raw, &assets); err != nil {
		t.Fatal(err)
	}
	if len(assets) == 0 {
		t.Fatal("no assets in manifest")
	}
	for _, a := range assets {
		b, err := fs.ReadFile(staticFiles, "static/"+a.Path)
		if err != nil {
			t.Errorf("%s (%s %s) is missing: run `make vendor-assets`", a.Path, a.Name, a.Version)
			continue
		}
		sum := sha256.Sum256(b)
		if got := hex.EncodeToString(sum[:]); got != a.SHA256 {
			t.Errorf("%s: checksum %s does not match the manifest's %s; vendored files must come from `make vendor-assets`", a.Path, got, a.SHA256)
		}
	}
}
