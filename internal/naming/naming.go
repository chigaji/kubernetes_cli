// Package naming provides deterministic Kubernetes-safe names.
package naming

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"unicode"
)

const maxDNSLabelLength = 63

// DNSLabel normalizes arbitrary text into a deterministic DNS-1123 label.
func DNSLabel(value string) string {
	var normalized strings.Builder
	lastHyphen := false
	for _, char := range strings.ToLower(value) {
		if (char >= 'a' && char <= 'z') || (char >= '0' && char <= '9') {
			normalized.WriteRune(char)
			lastHyphen = false
			continue
		}
		if !lastHyphen && normalized.Len() > 0 && (unicode.IsSpace(char) || char == '-' || char == '_' || char == '.' || char == '/') {
			normalized.WriteByte('-')
			lastHyphen = true
		}
	}
	result := strings.Trim(normalized.String(), "-")
	if result == "" {
		result = "resource-" + digest(value)
	}
	if len(result) <= maxDNSLabelLength {
		return result
	}
	prefixLength := maxDNSLabelLength - 1 - 8
	return strings.TrimRight(result[:prefixLength], "-") + "-" + digest(value)
}

// Join combines name components and normalizes the result as one DNS label.
func Join(parts ...string) string {
	return DNSLabel(strings.Join(parts, "-"))
}

func digest(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:4])
}
