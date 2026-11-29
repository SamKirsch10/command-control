// Package buildinfo exposes version information stamped into the binary at build time.
package buildinfo

import (
	"runtime"
	"runtime/debug"
)

// Set via -ldflags "-X github.com/samkirsch10/command-control/internal/buildinfo.Version=..." etc.
var (
	Version = "dev"
	Commit  = ""
	Date    = ""
)

// Info describes the running binary.
type Info struct {
	Version   string `json:"version"`
	Commit    string `json:"commit"`
	Date      string `json:"date"`
	GoVersion string `json:"go_version"`
	Platform  string `json:"platform"`
}

// Get returns build info, falling back to VCS data embedded by the Go toolchain
// when the ldflags were not set (e.g. `go run` or `go install`).
func Get() Info {
	info := Info{
		Version:   Version,
		Commit:    Commit,
		Date:      Date,
		GoVersion: runtime.Version(),
		Platform:  runtime.GOOS + "/" + runtime.GOARCH,
	}
	if bi, ok := debug.ReadBuildInfo(); ok && info.Commit == "" {
		var dirty bool
		for _, s := range bi.Settings {
			switch s.Key {
			case "vcs.revision":
				info.Commit = s.Value
			case "vcs.modified":
				dirty = s.Value == "true"
			case "vcs.time":
				if info.Date == "" {
					info.Date = s.Value
				}
			}
		}
		if dirty && info.Commit != "" {
			info.Commit += "-dirty"
		}
	}
	if info.Commit == "" {
		info.Commit = "unknown"
	}
	return info
}
