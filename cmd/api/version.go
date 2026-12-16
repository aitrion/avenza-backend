package main

import "strings"

// shortCommitLen is how many characters of a git commit SHA are reported.
const shortCommitLen = 7

// resolveVersion returns the version reported by /health and the startup log.
//
// A version injected at build time (-ldflags "-X main.version=...") wins.
// Otherwise the deploy platform's commit SHA is used: Render sets
// RENDER_GIT_COMMIT at runtime, and GIT_COMMIT covers other hosts.
// With neither, the build is a local one and reports "dev".
func resolveVersion(buildVersion string, getenv func(string) string) string {
	if buildVersion != "" && buildVersion != "dev" {
		return buildVersion
	}
	for _, key := range []string{"RENDER_GIT_COMMIT", "GIT_COMMIT"} {
		if sha := strings.TrimSpace(getenv(key)); sha != "" {
			if len(sha) > shortCommitLen {
				sha = sha[:shortCommitLen]
			}
			return sha
		}
	}
	return "dev"
}
