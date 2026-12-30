package marketplace

import "testing"

// joinSkillPath builds the repo path for a pre-install file read. The rel it
// receives comes straight off the /api/skills/detail/file query string, so it
// must not be able to climb out of the skill's own directory — rejecting only
// escapes from the repo root still lets "../" reach a sibling skill, or the
// repo's own files in a private repo the token can see.
func TestJoinSkillPathStaysInsideSkill(t *testing.T) {
	for _, tc := range []struct {
		name  string
		skill string
		rel   string
		want  string
	}{
		{"climbs to repo root", "skills/hello", "../../README.md", ""},
		{"climbs to a sibling skill", "skills/hello", "../other/secrets.md", ""},
		{"climbs one level", "skills/hello", "..", ""},
		{"absolute-looking escape", "skills/hello", "/../../README.md", ""},
		{"the skill file itself", "skills/hello", "SKILL.md", "skills/hello/SKILL.md"},
		{"a nested file", "skills/hello", "docs/a.md", "skills/hello/docs/a.md"},
		{"re-entry after a climb", "skills/hello", "../hello/SKILL.md", "skills/hello/SKILL.md"},
		{"repo-root skill is unrestricted", "", "README.md", "README.md"},
		{"repo-root skill still cannot climb", "", "../etc/passwd", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := joinSkillPath(tc.skill, tc.rel); got != tc.want {
				t.Errorf("joinSkillPath(%q, %q) = %q, want %q", tc.skill, tc.rel, got, tc.want)
			}
		})
	}
}
