// Package version carries the build identity, overridden at release time via
// -ldflags "-X github.com/akira-toriyama/furrow/v12/internal/version.<Field>=..."
// (see build.sh / .goreleaser.yaml). What the linker did not inject, Resolve
// takes from what the Go toolchain embedded in the binary (runtime/debug): the
// commit and date in a build from a checkout, the version in a
// `go install <package>@<version>`.
package version

import (
	"runtime/debug"
	"strings"
)

// Build identity, injected by the linker at release/install time. Do not set
// these here: "dev" with empty Commit/Date is how Resolve recognizes a build
// that the linker did not stamp.
var (
	// Version is the semver tag (or `git describe`) of the build.
	Version = "dev"
	// Commit is the full VCS revision the binary was built from.
	Commit = ""
	// Date is the commit/build timestamp (RFC 3339).
	Date = ""
)

// Info is the resolved build identity.
type Info struct {
	Version  string `json:"version"`
	Commit   string `json:"commit"`
	Date     string `json:"date"`
	Modified bool   `json:"modified"`
}

// Resolve returns the build identity of the running binary. It never panics and
// is safe to call repeatedly.
func Resolve() Info {
	info := Info{Version: Version, Commit: Commit, Date: Date}
	if info.Commit != "" && info.Date != "" {
		return info
	}
	if bi, ok := debug.ReadBuildInfo(); ok {
		info = resolve(info, bi)
	}
	return info
}

// resolve fills what the linker did not inject from bi. It is split from Resolve
// because a test binary cannot carry the build info of a `go install`.
//
// The module version counts only in a build without VCS stamps, which is what
// `go install <package>@<version>` makes. A build from a checkout stays "dev",
// although Go gives it a module version too: past the tag v12.0.0 that is
// v12.0.1-0.<time>-<commit>, which looks like a release and repeats the stamps.
func resolve(info Info, bi *debug.BuildInfo) Info {
	checkout := false
	for _, s := range bi.Settings {
		switch s.Key {
		case "vcs.revision":
			checkout = true
			if info.Commit == "" {
				info.Commit = s.Value
			}
		case "vcs.time":
			if info.Date == "" {
				info.Date = s.Value
			}
		case "vcs.modified":
			if s.Value == "true" {
				info.Modified = true
			}
		}
	}
	// "(devel)" is a build from a directory without VCS stamps.
	if v := bi.Main.Version; info.Version == "dev" && !checkout && v != "" && v != "(devel)" {
		info.Version = v
	}
	return info
}

// String renders the human one-liner shared by `furrow version` and
// `furrow --version`, e.g. "furrow v1.2.3 (abc1234, 2026-07-03T00:00:00Z)".
// The commit is shortened for readability; the full sha stays in the JSON form.
func (i Info) String() string {
	var b strings.Builder
	b.WriteString("furrow ")
	b.WriteString(i.Version)
	if i.Commit == "" {
		return b.String()
	}
	b.WriteString(" (")
	b.WriteString(shortCommit(i.Commit))
	if i.Modified {
		b.WriteString("-dirty")
	}
	if i.Date != "" {
		b.WriteString(", ")
		b.WriteString(i.Date)
	}
	b.WriteString(")")
	return b.String()
}

func shortCommit(c string) string {
	if len(c) > 7 {
		return c[:7]
	}
	return c
}
