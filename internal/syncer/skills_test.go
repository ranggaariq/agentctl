package syncer

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ranggaariq/agentctl/internal/config"
)

func writeSkillWithTime(t *testing.T, dir, content string, modTime time.Time) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "SKILL.md")
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(p, modTime, modTime); err != nil {
		t.Fatal(err)
	}
}

func TestSyncSkillsMergesAndPicksNewest(t *testing.T) {
	home := t.TempDir()
	paths := config.PathsFromHome(home, "")
	opts := config.DefaultOptions()

	oldTime := time.Date(2026, 4, 1, 10, 0, 0, 0, time.UTC)
	newTime := time.Date(2026, 8, 1, 10, 0, 0, 0, time.UTC)

	// 1. Skill only in Claude -> promoted to ~/.agents/skills and symlinked back in Claude
	writeSkillWithTime(t, filepath.Join(paths.ClaudeSkillsDir, "claude-only"), "v1 claude", oldTime)

	// 2. Skill only in Codex -> promoted to ~/.agents/skills, symlinked in Claude, duplicate removed from Codex
	writeSkillWithTime(t, filepath.Join(paths.CodexSkillsDir, "codex-only"), "v1 codex", oldTime)

	// 3. Skill in both Claude (older) and Codex (newer) -> Codex version wins, Claude copy backed up
	writeSkillWithTime(t, filepath.Join(paths.ClaudeSkillsDir, "shared-skill"), "old version", oldTime)
	writeSkillWithTime(t, filepath.Join(paths.CodexSkillsDir, "shared-skill"), "new version", newTime)

	// Dry-run first: must not mutate anything
	dryOpts := opts
	dryOpts.DryRun = true
	drySummary, err := SyncSkills(paths, dryOpts)
	if err != nil {
		t.Fatalf("SyncSkills dry-run: %v", err)
	}
	if drySummary.Synced != 3 {
		t.Fatalf("dry-run Synced = %d, want 3", drySummary.Synced)
	}
	if _, err := os.Stat(filepath.Join(paths.AgentsSkillsDir, "claude-only")); !os.IsNotExist(err) {
		t.Fatalf("dry-run should not create ~/.agents/skills/claude-only")
	}

	// Real sync
	summary, err := SyncSkills(paths, opts)
	if err != nil {
		t.Fatalf("SyncSkills: %v", err)
	}
	if summary.Synced != 3 {
		t.Fatalf("Synced = %d, want 3", summary.Synced)
	}
	if summary.BackedUp != 1 {
		t.Fatalf("BackedUp = %d, want 1 (older shared-skill from claude)", summary.BackedUp)
	}

	// Verify winning content of shared-skill
	got, err := os.ReadFile(filepath.Join(paths.AgentsSkillsDir, "shared-skill", "SKILL.md"))
	if err != nil {
		t.Fatalf("read canonical shared-skill: %v", err)
	}
	if string(got) != "new version" {
		t.Errorf("shared-skill content = %q, want %q", string(got), "new version")
	}

	// Verify Claude has symlinks to all 3 skills
	for _, name := range []string{"claude-only", "codex-only", "shared-skill"} {
		p := filepath.Join(paths.ClaudeSkillsDir, name)
		st, err := os.Lstat(p)
		if err != nil {
			t.Fatalf("expected claude link %s: %v", name, err)
		}
		if st.Mode()&os.ModeSymlink == 0 {
			t.Errorf("expected %s to be a symlink", p)
		}
	}

	// Verify redundant Codex directories were cleaned up
	for _, name := range []string{"codex-only", "shared-skill"} {
		if _, err := os.Lstat(filepath.Join(paths.CodexSkillsDir, name)); !os.IsNotExist(err) {
			t.Errorf("expected duplicate %s removed from ~/.codex/skills", name)
		}
	}

	// Verify backup exists for older shared-skill
	bak, err := os.ReadFile(filepath.Join(summary.BackupDir, "claude", "shared-skill", "SKILL.md"))
	if err != nil {
		t.Fatalf("expected backup of older shared-skill: %v", err)
	}
	if string(bak) != "old version" {
		t.Errorf("backup content = %q, want %q", string(bak), "old version")
	}

	// Running SyncSkills a second time must be idempotent (0 changes)
	summary2, err := SyncSkills(paths, opts)
	if err != nil {
		t.Fatalf("second SyncSkills: %v", err)
	}
	if summary2.Synced != 0 || summary2.AlreadyOK != 3 {
		t.Errorf("second run: Synced=%d AlreadyOK=%d, want 0 and 3", summary2.Synced, summary2.AlreadyOK)
	}
}
