package skills

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRelinkRepairsDanglingUnionLink(t *testing.T) {
	r := rootsIn(t)
	writeSkill(t, r.Native[SourceClaude], "moved", "skill", "")
	if _, err := RelinkRoots(r); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(r.Native[SourceClaude], "moved")); err != nil {
		t.Fatal(err)
	}
	writeSkill(t, r.Native[SourceCodex], "moved", "skill", "")

	rep, err := RelinkRoots(r)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Actions) != 1 || rep.Actions[0].Status != "linked" {
		t.Fatalf("actions = %+v, want moved skill linked", rep.Actions)
	}
	if _, err := filepath.EvalSymlinks(filepath.Join(r.Agents, "moved")); err != nil {
		t.Fatalf("repaired union link does not resolve: %v", err)
	}
}
