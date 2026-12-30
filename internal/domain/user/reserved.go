package user

import (
	_ "embed"
	"strings"
)

//go:embed reserved_usernames.txt
var reservedUsernamesRaw string

// minCustomUsernameLen is the minimum length for user-chosen usernames.
// Shorter names are reserved for official/system use.
const minCustomUsernameLen = 5

var (
	reservedPrefixes []string
	reservedExact    map[string]struct{}
)

func init() {
	prefixes, exact := parseReservedFile(reservedUsernamesRaw)
	reservedPrefixes = prefixes
	reservedExact = exact
}

// IsReservedUsername returns true if the given username is blocked from
// registration. Checks (in order):
//  1. Length < minCustomUsernameLen (short names reserved for official use)
//  2. System prefixes (entries ending with * in the file)
//  3. Exact-match blocklist
func IsReservedUsername(username string) bool {
	if len(username) < minCustomUsernameLen {
		return true
	}
	for _, p := range reservedPrefixes {
		if strings.HasPrefix(username, p) {
			return true
		}
	}
	_, blocked := reservedExact[username]
	return blocked
}

func parseReservedFile(raw string) (prefixes []string, exact map[string]struct{}) {
	exact = make(map[string]struct{})
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasSuffix(line, "*") {
			prefixes = append(prefixes, strings.TrimSuffix(line, "*"))
		} else {
			exact[line] = struct{}{}
		}
	}
	return
}
