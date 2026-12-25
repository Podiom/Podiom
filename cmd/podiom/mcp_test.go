package main

import (
	"slices"
	"strings"
	"testing"
)

// mcp show lists a server's agents in the same order on every run, although
// the assignments arrive as a map (issue #641).
func TestAssignedAgentsIsSortedAndStable(t *testing.T) {
	assignments := map[string][]string{
		"mira":  {"homeassistant"},
		"rowan": {"homeassistant", "github"},
		"sage":  {"homeassistant"},
		"vera":  {"homeassistant"},
		"atlas": {"homeassistant"},
		"juno":  {"homeassistant"},
		"otto":  {"github"},
	}
	want := []string{"atlas", "juno", "mira", "rowan", "sage", "vera"}
	seen := map[string]bool{}
	for range 200 {
		got := assignedAgents(assignments, "homeassistant")
		seen[strings.Join(got, ",")] = true
		if !slices.Equal(got, want) {
			t.Fatalf("assignedAgents = %v, want %v", got, want)
		}
	}
	if len(seen) != 1 {
		t.Fatalf("%d distinct orderings over 200 runs, want 1", len(seen))
	}
	if got := assignedAgents(assignments, "slack"); len(got) != 0 {
		t.Fatalf("unassigned server lists %v, want none", got)
	}
}
