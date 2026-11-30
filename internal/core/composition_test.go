package core

import (
	"bytes"
	"strings"
	"testing"
)

// TestTruncateLinesBoundary pins the budget to n lines, not n-1. SplitAfter
// leaves an empty element after a trailing newline, and counting it marked a
// file of exactly n lines as truncated.
func TestTruncateLinesBoundary(t *testing.T) {
	const marker = "<!-- memory truncated to fit injection budget -->"

	for _, n := range []int{1, 3, memoryBudgetLines} {
		exact := []byte(strings.Repeat("line\n", n))
		if got := truncateLines(exact, n); !bytes.Equal(got, exact) {
			t.Fatalf("n=%d: exactly n lines changed to %q", n, got)
		}

		over := []byte(strings.Repeat("line\n", n+1))
		got := truncateLines(over, n)
		if !bytes.Contains(got, []byte(marker)) {
			t.Fatalf("n=%d: n+1 lines not marked as truncated: %q", n, got)
		}
		if kept := strings.Count(string(got[:bytes.Index(got, []byte(marker))]), "line"); kept != n {
			t.Fatalf("n=%d: kept %d lines, want %d", n, kept, n)
		}
	}

	noNewline := []byte("a\nb\nc")
	if got := truncateLines(noNewline, 3); !bytes.Equal(got, noNewline) {
		t.Fatalf("no trailing newline changed to %q", got)
	}

	long := []byte(strings.Repeat("line\n", 5))
	if got := truncateLines(long, 0); !bytes.Equal(got, long) {
		t.Fatalf("n=0 should mean no limit, got %q", got)
	}
	if got := truncateLines(nil, 3); len(got) != 0 {
		t.Fatalf("empty input changed to %q", got)
	}
}
