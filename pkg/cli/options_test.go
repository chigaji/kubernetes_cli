package cli

import (
	"reflect"
	"strings"
	"testing"
)

func TestParseReplicaOverrides(t *testing.T) {
	t.Parallel()

	got, err := ParseReplicaOverrides([]string{"web=3", "worker=0"})
	if err != nil {
		t.Fatalf("ParseReplicaOverrides() error = %v", err)
	}
	want := map[string]int32{"web": 3, "worker": 0}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ParseReplicaOverrides() = %#v, want %#v", got, want)
	}
}

func TestParseReplicaOverrides_RejectsInvalidValues(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		value []string
		want  string
	}{
		{name: "missing separator", value: []string{"web"}, want: "service=count"},
		{name: "negative", value: []string{"web=-1"}, want: "non-negative"},
		{name: "not numeric", value: []string{"web=many"}, want: "non-negative"},
		{name: "duplicate", value: []string{"web=1", "web=2"}, want: "more than once"},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			_, err := ParseReplicaOverrides(test.value)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("ParseReplicaOverrides() error = %v, want containing %q", err, test.want)
			}
		})
	}
}
