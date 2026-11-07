// Package buildinfo exposes version metadata injected at build time.
package buildinfo

import "strings"

var (
	Version   = "dev"
	Commit    = ""
	BuildDate = ""
)

// VersionString returns a short version for display. CI passes the full commit
// hash; release builds can pass a tag instead.
func VersionString() string {
	if Version != "" && Version != "dev" {
		return shortenHash(Version)
	}
	if Commit != "" {
		return shortenHash(Commit)
	}
	return "dev"
}

func shortenHash(value string) string {
	if len(value) > 7 && isHex(value) {
		return value[:7]
	}
	return value
}

func isHex(value string) bool {
	for _, r := range strings.ToLower(value) {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}
