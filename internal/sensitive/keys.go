// Package sensitive classifies configuration keys without inspecting values.
package sensitive

import (
	"regexp"
	"strings"
)

var keyPattern = regexp.MustCompile(`(^|_)(PASSWORD|PASSWD|PASS|SECRET|TOKEN|API_KEY|PRIVATE_KEY|ACCESS_KEY|CREDENTIAL|CREDENTIALS|AUTH|CONNECTION_STRING|DATABASE_URL|DB_URL|DSN)($|_)`)

// Key reports whether a configuration key looks sensitive.
func Key(name string) bool {
	normalized := strings.ToUpper(strings.TrimSpace(name))
	return keyPattern.MatchString(normalized)
}
