package syncer

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/ranggaariq/agentctl/internal/config"
)

type skillLocation struct {
	Label    string
	Dir      string
	Priority int
}

type skillCandidate struct {
	Label      string
	EntryPath  string
	RealPath   string
	LinkTarget string
	IsSymlink  bool
	Hash       string
	MaxMtime   time.Time
	Priority   int
}

type SkillSyncSummary struct {
	TotalSkills int
	Synced      int
	AlreadyOK   int
	Skipped     int
	BackedUp    int
	BackupDir   string
}

func skillLocations(paths config.Paths) []skillLocation {
	return []skillLocation{
		{Label: "agents", Dir: paths.AgentsSkillsDir, Priority: 100},
		{Label: "claude", Dir: paths.ClaudeSkillsDir, Priority: 80},
		{Label: "codex", Dir: paths.CodexSkillsDir, Priority: 70},
		{Label: "agy-cli", Dir: paths.AgyCLISkillsDir, Priority: 60},
		{Label: "agy-ide", Dir: paths.AgySkillsDir, Priority: 50},
		{Label: "omp", Dir: paths.OmpSkillsDir, Priority: 40},
		{Label: "commandcode", Dir: paths.CommandCodeSkillsDir, Priority: 30},
	}
}

// SyncSkills consolidates skills found across all agent skill directories into
// ~/.agents/skills (canonical) and symlinks them into ~/.claude/skills.
// When multiple copies of the same skill exist with different contents, the most
// recently modified version (or --prefer <agent>) wins, and older copies are
// backed up to ~/.agentctl/backups/sync-<timestamp>/.
func SyncSkills(paths config.Paths, opts config.Options) (SkillSyncSummary, error) {
	if err := paths.EnsureDirs(); err != nil {
		return SkillSyncSummary{}, err
	}

	locs := skillLocations(paths)
	byName := make(map[string][]skillCandidate)

	for _, loc := range locs {
		entries, err := os.ReadDir(loc.Dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			name := e.Name()
			if strings.HasPrefix(name, ".") {
				continue
			}
			entryPath := filepath.Join(loc.Dir, name)
			skillMD := filepath.Join(entryPath, "SKILL.md")
			st, err := os.Stat(skillMD)
			if err != nil || st.IsDir() {
				continue
			}

			lst, err := os.Lstat(entryPath)
			if err != nil {
				continue
			}
			isSym := lst.Mode()&os.ModeSymlink != 0
			var linkTarget string
			if isSym {
				linkTarget, _ = os.Readlink(entryPath)
			}
			realPath, err := filepath.EvalSymlinks(entryPath)
			if err != nil {
				realPath = entryPath
			}

			hash, maxMtime, err := inspectSkillTree(realPath)
			if err != nil {
				continue
			}

			byName[name] = append(byName[name], skillCandidate{
				Label:      loc.Label,
				EntryPath:  entryPath,
				RealPath:   realPath,
				LinkTarget: linkTarget,
				IsSymlink:  isSym,
				Hash:       hash,
				MaxMtime:   maxMtime,
				Priority:   loc.Priority,
			})
		}
	}

	names := make([]string, 0, len(byName))
	for name := range byName {
		names = append(names, name)
	}
	sort.Strings(names)

	summary := SkillSyncSummary{
		TotalSkills: len(names),
		BackupDir:   filepath.Join(paths.BackupsDir, "sync-"+time.Now().UTC().Format("20060102-150405")),
	}

	excludeSet := make(map[string]bool, len(opts.Exclude))
	for _, ex := range opts.Exclude {
		excludeSet[strings.TrimSpace(ex)] = true
	}

	for _, name := range names {
		if excludeSet[name] {
			summary.Skipped++
			continue
		}
		cands := byName[name]
		winner := pickWinner(cands, opts.PreferAgent)

		canonicalPath := filepath.Join(paths.AgentsSkillsDir, name)
		claudePath := filepath.Join(paths.ClaudeSkillsDir, name)

		changed, backups, err := reconcileSkill(paths, opts, name, cands, winner, canonicalPath, claudePath, summary.BackupDir)
		if err != nil {
			return summary, fmt.Errorf("sync skill %q: %w", name, err)
		}
		summary.BackedUp += backups
		if changed {
			summary.Synced++
		} else {
			summary.AlreadyOK++
		}
	}

	if summary.Synced == 0 {
		config.OK("Skills already in sync (%d checked, %d skipped)", summary.TotalSkills, summary.Skipped)
	} else if opts.DryRun {
		config.Info("[dry-run] Skill sync plan: %d to sync, %d already OK, %d skipped (%d backup(s) would be created)",
			summary.Synced, summary.AlreadyOK, summary.Skipped, summary.BackedUp)
	} else {
		config.OK("Synced %d skill(s) (%d already OK, %d skipped)", summary.Synced, summary.AlreadyOK, summary.Skipped)
		if summary.BackedUp > 0 {
			config.Info("Backups saved in %s (%d item(s))", summary.BackupDir, summary.BackedUp)
		}
	}

	return summary, nil
}

func pickWinner(cands []skillCandidate, preferAgent string) skillCandidate {
	if preferAgent != "" {
		pref := strings.ToLower(strings.TrimSpace(preferAgent))
		for _, c := range cands {
			if c.Label == pref || (pref == "agy" && (c.Label == "agy-cli" || c.Label == "agy-ide")) {
				return c
			}
		}
	}

	sorted := make([]skillCandidate, len(cands))
	copy(sorted, cands)
	sort.SliceStable(sorted, func(i, j int) bool {
		if !sorted[i].MaxMtime.Equal(sorted[j].MaxMtime) {
			return sorted[i].MaxMtime.After(sorted[j].MaxMtime)
		}
		if sorted[i].Priority != sorted[j].Priority {
			return sorted[i].Priority > sorted[j].Priority
		}
		return sorted[i].IsSymlink && !sorted[j].IsSymlink
	})
	return sorted[0]
}

func reconcileSkill(
	paths config.Paths,
	opts config.Options,
	name string,
	cands []skillCandidate,
	winner skillCandidate,
	canonicalPath string,
	claudePath string,
	backupRoot string,
) (changed bool, backups int, err error) {
	byLabel := make(map[string]skillCandidate, len(cands))
	for _, c := range cands {
		byLabel[c.Label] = c
	}

	// Step 1: Ensure canonical ~/.agents/skills/<name> holds or points to winner.
	agentsCand, hasAgents := byLabel["agents"]
	needCanonicalUpdate := !hasAgents || agentsCand.Hash != winner.Hash

	if needCanonicalUpdate {
		changed = true
		reason := fmt.Sprintf("from %s (%s)", winner.Label, winner.MaxMtime.UTC().Format("2006-01-02"))
		if hasAgents && agentsCand.Hash != winner.Hash {
			reason = fmt.Sprintf("updated from %s (%s > %s)",
				winner.Label,
				winner.MaxMtime.UTC().Format("2006-01-02"),
				agentsCand.MaxMtime.UTC().Format("2006-01-02"),
			)
		}

		if opts.DryRun {
			if hasAgents && !agentsCand.IsSymlink && agentsCand.Hash != winner.Hash {
				backups++
				config.Info("[dry-run] skill %-28s backup old agents copy & promote %s", name, reason)
			} else {
				config.Info("[dry-run] skill %-28s promote to ~/.agents/skills (%s)", name, reason)
			}
		} else {
			if hasAgents {
				if !agentsCand.IsSymlink && agentsCand.Hash != winner.Hash {
					if err := backupDir(canonicalPath, filepath.Join(backupRoot, "agents", name)); err != nil {
						return changed, backups, err
					}
					backups++
				}
				if err := os.RemoveAll(canonicalPath); err != nil {
					return changed, backups, err
				}
			}

			if winner.IsSymlink {
				if err := os.Symlink(winner.LinkTarget, canonicalPath); err != nil {
					return changed, backups, err
				}
			} else {
				if err := copyDir(winner.RealPath, canonicalPath); err != nil {
					return changed, backups, err
				}
			}
		}
	}

	// Step 2: Ensure ~/.claude/skills/<name> symlinks to canonical ~/.agents/skills/<name>.
	if opts.HasAgent("claude") {
		claudeCand, hasClaude := byLabel["claude"]
		claudeNeedsLink := !hasClaude || !claudeCand.IsSymlink || claudeCand.Hash != winner.Hash ||
			(claudeCand.RealPath != winner.RealPath && claudeCand.LinkTarget != canonicalPath)

		if claudeNeedsLink {
			changed = true
			if opts.DryRun {
				if hasClaude && !claudeCand.IsSymlink {
					if claudeCand.Hash != winner.Hash {
						backups++
						config.Info("[dry-run] skill %-28s backup older claude copy & symlink -> ~/.agents/skills/%s", name, name)
					} else {
						config.Info("[dry-run] skill %-28s dedupe claude copy -> symlink ~/.agents/skills/%s", name, name)
					}
				} else {
					config.Info("[dry-run] skill %-28s link ~/.claude/skills/%s -> ~/.agents/skills/%s", name, name, name)
				}
			} else {
				if hasClaude {
					if !claudeCand.IsSymlink && claudeCand.Hash != winner.Hash {
						if err := backupDir(claudePath, filepath.Join(backupRoot, "claude", name)); err != nil {
							return changed, backups, err
						}
						backups++
					}
					if err := os.RemoveAll(claudePath); err != nil {
						return changed, backups, err
					}
				}
				if err := os.Symlink(canonicalPath, claudePath); err != nil {
					return changed, backups, err
				}
			}
		}
	}

	// Step 3: Deduplicate redundant real directories in other agent folders
	// (Codex, AGY, OMP, CommandCode already read ~/.agents/skills natively).
	for _, c := range cands {
		if c.Label == "agents" || c.Label == "claude" {
			continue
		}
		if c.IsSymlink && c.RealPath == winner.RealPath {
			continue
		}
		changed = true
		if opts.DryRun {
			if !c.IsSymlink && c.Hash != winner.Hash {
				backups++
				config.Info("[dry-run] skill %-28s backup & remove duplicate in %s (covered by ~/.agents/skills)", name, c.Label)
			} else {
				config.Info("[dry-run] skill %-28s remove redundant duplicate in %s (covered by ~/.agents/skills)", name, c.Label)
			}
		} else {
			if !c.IsSymlink && c.Hash != winner.Hash {
				if err := backupDir(c.EntryPath, filepath.Join(backupRoot, c.Label, name)); err != nil {
					return changed, backups, err
				}
				backups++
			}
			if err := os.RemoveAll(c.EntryPath); err != nil {
				return changed, backups, err
			}
		}
	}

	return changed, backups, nil
}

func inspectSkillTree(root string) (string, time.Time, error) {
	var files []string
	var maxMtime time.Time

	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return nil
		}
		if fi, err := d.Info(); err == nil {
			if fi.ModTime().After(maxMtime) {
				maxMtime = fi.ModTime()
			}
		}
		files = append(files, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		return "", time.Time{}, err
	}

	slices.Sort(files)
	h := sha256.New()
	for _, rel := range files {
		_, _ = io.WriteString(h, rel)
		_, _ = h.Write([]byte{0})
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			return "", time.Time{}, err
		}
		_, _ = h.Write(data)
		_, _ = h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil)), maxMtime, nil
}

func backupDir(src, dst string) error {
	return copyDir(src, dst)
}

func copyDir(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if d.Type()&os.ModeSymlink != 0 {
			linkDest, err := os.Readlink(path)
			if err != nil {
				return err
			}
			return os.Symlink(linkDest, target)
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		defer in.Close()

		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, fi.Mode().Perm())
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(out, in)
		closeErr := out.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
		_ = os.Chtimes(target, fi.ModTime(), fi.ModTime())
		return nil
	})
}
