package core

import "testing"

func TestTruncateLinesBudgetBoundary(t *testing.T) {
	const marker = "\n\n<!-- memory truncated to fit injection budget -->\n"
	for _, tc := range []struct {
		name string
		in   string
		n    int
		want string
	}{
		{"at budget with newline", "a\nb\nc\n", 3, "a\nb\nc\n"},
		{"at budget without newline", "a\nb\nc", 3, "a\nb\nc"},
		{"over budget", "a\nb\nc\n", 2, "a\nb" + marker},
		{"blank line at budget", "a\n\n", 2, "a\n\n"},
		{"unlimited", "a\nb\n", 0, "a\nb\n"},
		{"empty", "", 1, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := string(truncateLines([]byte(tc.in), tc.n)); got != tc.want {
				t.Errorf("truncateLines(%q, %d) = %q, want %q", tc.in, tc.n, got, tc.want)
			}
		})
	}
}
