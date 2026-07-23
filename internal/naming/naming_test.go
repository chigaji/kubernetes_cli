package naming

import (
	"strings"
	"testing"
)

func TestDNSLabel(t *testing.T) {
	t.Parallel()

	if got, want := DNSLabel("My_Web.Service"), "my-web-service"; got != want {
		t.Fatalf("DNSLabel() = %q, want %q", got, want)
	}
	long := DNSLabel(strings.Repeat("very-long-name-", 8))
	if len(long) > 63 || !strings.Contains(long, "-") {
		t.Fatalf("long DNSLabel() = %q (length %d)", long, len(long))
	}
	if DNSLabel("!!!") == "" {
		t.Fatal("DNSLabel() returned an empty fallback")
	}
}
