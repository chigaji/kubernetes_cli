package parser

import (
	"strings"
	"testing"
)

func TestInterpolateString(t *testing.T) {
	t.Parallel()

	environment := map[string]string{"SET": "value", "EMPTY": ""}
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{name: "simple", input: "$SET", want: "value"},
		{name: "braced", input: "prefix-${SET}-suffix", want: "prefix-value-suffix"},
		{name: "unset default", input: "${UNSET:-default}", want: "default"},
		{name: "empty colon default", input: "${EMPTY:-default}", want: "default"},
		{name: "empty non-colon default", input: "${EMPTY-default}", want: ""},
		{name: "alternate", input: "${SET:+alternate}", want: "alternate"},
		{name: "escaped dollar", input: "$$SET", want: "$SET"},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			got, err := interpolateString(test.input, environment)
			if err != nil {
				t.Fatalf("interpolateString() error = %v", err)
			}
			if got != test.want {
				t.Fatalf("interpolateString() = %q, want %q", got, test.want)
			}
		})
	}
}

func TestInterpolateString_RequiredVariable(t *testing.T) {
	t.Parallel()

	_, err := interpolateString("${MISSING:?configure it}", map[string]string{})
	if err == nil || !strings.Contains(err.Error(), "configure it") {
		t.Fatalf("interpolateString() error = %v, want required-variable error", err)
	}
}
