package sensitive

import "testing"

func TestKey(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		want bool
	}{
		{name: "DATABASE_PASSWORD", want: true},
		{name: "api_token_value", want: true},
		{name: "PRIVATE_KEY", want: true},
		{name: "MONKEY", want: false},
		{name: "KEYBOARD_LAYOUT", want: false},
		{name: "PUBLIC_URL", want: false},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			if got := Key(test.name); got != test.want {
				t.Fatalf("Key(%q) = %t, want %t", test.name, got, test.want)
			}
		})
	}
}
