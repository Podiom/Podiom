package skills

import (
	"os"
	"path/filepath"
	"testing"
)

// Two providers ship a "deploy" skill with different bodies. The first relink
// creates the union link to the claude copy; the codex copy then meets a union
// symlink pointing at another skill. ScanRoots flags this as a conflict, so
// RelinkRoots must report the codex entry as "conflict" too (#603), and must
// leave the existing link untouched.
func TestRelinkReportsConflictForDifferingSymlinkedSkill(t *testing.T) {
	r := rootsIn(t)
	writeSkill(t, r.Native[SourceClaude], "deploy", "claude variant", "claude body")
	writeSkill(t, r.Native[SourceCodex], "deploy", "codex variant", "codex body")

	got, err := ScanRoots(r)
	if err != nil {
		t.Fatal(err)
	}
	if deploy := find(got, "deploy"); deploy == nil || !deploy.Conflict {
		t.Fatalf("ScanRoots should flag deploy as a conflict, got %+v", deploy)
	}

	rep, err := RelinkRoots(r)
	if err != nil {
		t.Fatal(err)
	}
	var codex *LinkAction
	for i := range rep.Actions {
		if rep.Actions[i].Name == "deploy" && rep.Actions[i].Source == SourceCodex {
			codex = &rep.Actions[i]
		}
	}
	if codex == nil {
		t.Fatalf("no codex action for deploy in %+v", rep.Actions)
	}
	if codex.Status != "conflict" {
		t.Errorf("codex deploy status = %q, want %q", codex.Status, "conflict")
	}

	// Reporting only: the union link still points at the claude copy.
	target, err := filepath.EvalSymlinks(filepath.Join(r.Agents, "deploy"))
	if err != nil {
		t.Fatal(err)
	}
	want, err := filepath.EvalSymlinks(filepath.Join(r.Native[SourceClaude], "deploy"))
	if err != nil {
		t.Fatal(err)
	}
	if target != want {
		t.Errorf("union link resolves to %q, want %q (left untouched)", target, want)
	}
	if _, err := os.Lstat(filepath.Join(r.Agents, "deploy")); err != nil {
		t.Fatal(err)
	}
}
