package skill

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ranggaariq/agentctl/internal/config"
)

func makeSkillFile(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("# test skill\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestDiscoverManifestAndAll(t *testing.T) {
	repo := t.TempDir()
	makeSkillFile(t, filepath.Join(repo, "skills", "engineering", "tdd"))
	makeSkillFile(t, filepath.Join(repo, "skills", "in-progress", "draft"))

	manifestDir := filepath.Join(repo, ".claude-plugin")
	if err := os.MkdirAll(manifestDir, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := `{"name":"demo","skills":["./skills/engineering/tdd"]}`
	if err := os.WriteFile(filepath.Join(manifestDir, "plugin.json"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}

	// Default respects plugin.json
	got, err := Discover(repo, false, nil)
	if err != nil {
		t.Fatalf("Discover default: %v", err)
	}
	if len(got) != 1 || got[0].Name != "tdd" {
		t.Fatalf("Discover default = %+v, want [tdd]", got)
	}

	// --all ignores plugin.json filter
	all, err := Discover(repo, true, nil)
	if err != nil {
		t.Fatalf("Discover all: %v", err)
	}
	if len(all) != 2 {
		t.Fatalf("Discover all count = %d, want 2 (%+v)", len(all), all)
	}

	// --skill filter selects specific skill even if excluded from plugin.json
	filtered, err := Discover(repo, false, []string{"draft"})
	if err != nil {
		t.Fatalf("Discover filter: %v", err)
	}
	if len(filtered) != 1 || filtered[0].Name != "draft" {
		t.Fatalf("Discover filter = %+v, want [draft]", filtered)
	}
}

func TestAddAndRemoveLocalSkill(t *testing.T) {
	home := t.TempDir()
	paths := config.PathsFromHome(home, "")
	opts := config.DefaultOptions()

	src := t.TempDir()
	makeSkillFile(t, filepath.Join(src, "my-skill"))

	if err := Add(paths, opts, src); err != nil {
		t.Fatalf("Add: %v", err)
	}

	for _, p := range []string{
		filepath.Join(paths.AgentsSkillsDir, "my-skill", "SKILL.md"),
		filepath.Join(paths.ClaudeSkillsDir, "my-skill", "SKILL.md"),
	} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("expected readable skill at %s: %v", p, err)
		}
	}

	if err := Remove(paths, opts, "my-skill"); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(paths.AgentsSkillsDir, "my-skill")); !os.IsNotExist(err) {
		t.Errorf("expected symlink removed from ~/.agents/skills")
	}
	if _, err := os.Lstat(filepath.Join(paths.ClaudeSkillsDir, "my-skill")); !os.IsNotExist(err) {
		t.Errorf("expected symlink removed from ~/.claude/skills")
	}
}
