package skill

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/ranggaariq/agentctl/internal/config"
	"github.com/ranggaariq/agentctl/internal/registry"
)

type Discovered struct {
	Name string
	Dir  string
}

type pluginManifest struct {
	Skills []string `json:"skills"`
}

var skipWalkDirs = map[string]bool{
	".git":          true,
	"node_modules":  true,
	".out-of-scope": true,
	".github":       true,
	".changeset":    true,
	"dist":          true,
	"build":         true,
}

// Discover finds skill directories containing SKILL.md under root.
// If .claude-plugin/plugin.json declares a "skills" list and neither includeAll nor filters
// are set, only those declared skills are returned.
func Discover(root string, includeAll bool, filters []string) ([]Discovered, error) {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}

	var found []Discovered
	seen := make(map[string]bool)

	addDir := func(dir string) {
		absDir, err := filepath.Abs(dir)
		if err != nil {
			return
		}
		if st, err := os.Stat(filepath.Join(absDir, "SKILL.md")); err != nil || st.IsDir() {
			return
		}
		name := filepath.Base(absDir)
		if len(filters) > 0 && !slices.Contains(filters, name) {
			return
		}
		if !seen[name] {
			seen[name] = true
			found = append(found, Discovered{Name: name, Dir: absDir})
		}
	}

	usedManifest := false
	if !includeAll && len(filters) == 0 {
		manifestPath := filepath.Join(absRoot, ".claude-plugin", "plugin.json")
		if raw, err := os.ReadFile(manifestPath); err == nil {
			var pm pluginManifest
			if json.Unmarshal(raw, &pm) == nil && len(pm.Skills) > 0 {
				usedManifest = true
				for _, rel := range pm.Skills {
					addDir(filepath.Join(absRoot, rel))
				}
			}
		}
	}

	if !usedManifest {
		err := filepath.WalkDir(absRoot, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if !d.IsDir() {
				return nil
			}
			if path != absRoot && skipWalkDirs[d.Name()] {
				return filepath.SkipDir
			}
			if st, err := os.Stat(filepath.Join(path, "SKILL.md")); err == nil && !st.IsDir() {
				addDir(path)
				return filepath.SkipDir
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}

	return found, nil
}

// Add clones/pulls a skill repo (or uses a local dir) and symlinks discovered skills globally.
func Add(paths config.Paths, opts config.Options, rawTarget string) error {
	if rawTarget == "" {
		return fmt.Errorf("missing skill URL, owner/repo, or local path")
	}
	if err := paths.EnsureDirs(); err != nil {
		return err
	}

	var sourceType, sourceURL, slug, repoDir, commit string
	if st, err := os.Stat(rawTarget); err == nil && st.IsDir() {
		abs, err := filepath.Abs(rawTarget)
		if err != nil {
			return err
		}
		sourceType = "local"
		sourceURL = abs
		slug = opts.CustomName
		if slug == "" {
			slug = filepath.Base(abs)
		}
		repoDir = abs
	} else if registry.IsGitURL(rawTarget) || registry.IsGitHubShorthand(rawTarget) {
		sourceType = "git"
		sourceURL = registry.NormalizeGitURL(rawTarget)
		slug = opts.CustomName
		if slug == "" {
			slug = registry.RepoSlug(sourceURL)
		}
		repoDir = filepath.Join(paths.ReposDir, "skills", slug)

		if st, err := os.Stat(filepath.Join(repoDir, ".git")); err == nil && st.IsDir() {
			config.Info("Repo already cloned at %s — pulling latest...", repoDir)
			if !opts.DryRun {
				if err := registry.GitPull(repoDir); err != nil {
					return err
				}
			}
		} else {
			config.Info("Cloning %s -> %s", sourceURL, repoDir)
			if !opts.DryRun {
				if err := registry.GitClone(sourceURL, repoDir); err != nil {
					return err
				}
			}
		}

		if st, err := os.Stat(filepath.Join(repoDir, ".git")); err == nil && st.IsDir() {
			commit, _ = registry.GitHead(repoDir)
		}
	} else {
		return fmt.Errorf("invalid skill target %q: provide a Git URL, GitHub owner/repo, or local directory", rawTarget)
	}

	if opts.DryRun {
		if _, err := os.Stat(repoDir); err != nil {
			config.Info("[dry-run] Would clone %s and link discovered skills globally.", sourceURL)
			return nil
		}
	}

	discovered, err := Discover(repoDir, opts.IncludeAllSkills, opts.FilterSkills)
	if err != nil {
		return err
	}
	if len(discovered) == 0 {
		return fmt.Errorf("no SKILL.md files found in %s", repoDir)
	}

	var installed []string
	for _, s := range discovered {
		if linkSkill(paths, opts, s.Name, s.Dir) {
			installed = append(installed, s.Name)
		}
	}

	if !opts.DryRun {
		reg, err := registry.Load(paths.RegistryFile)
		if err != nil {
			return err
		}
		reg.Skills[slug] = registry.SkillEntry{
			SourceType: sourceType,
			Source:     sourceURL,
			RepoDir:    repoDir,
			Commit:     commit,
			IncludeAll: opts.IncludeAllSkills,
			Skills:     installed,
			UpdatedAt:  time.Now().UTC().Format(time.RFC3339),
		}
		if err := registry.Save(paths.RegistryFile, reg); err != nil {
			return err
		}
	}

	config.OK("Installed %d skill(s) from '%s'", len(installed), slug)
	config.Info("Accessible globally by: Claude Code (~/.claude/skills), Codex / AGY / OMP / CommandCode (~/.agents/skills)")
	if len(installed) > 0 {
		fmt.Printf("  %s %s\n", config.Dim("Skills:"), strings.Join(installed, ", "))
	}
	return nil
}

// Remove unlinks skills belonging to query and deletes the managed repo copy.
func Remove(paths config.Paths, opts config.Options, query string) error {
	if query == "" {
		return fmt.Errorf("missing skill repo/slug or skill name to remove")
	}
	if err := paths.EnsureDirs(); err != nil {
		return err
	}

	reg, err := registry.Load(paths.RegistryFile)
	if err != nil {
		return err
	}

	if key := reg.FindSkillKey(query); key != "" {
		entry := reg.Skills[key]
		for _, s := range entry.Skills {
			unlinkSkill(paths, opts, s, entry.RepoDir)
		}
		managedPrefix := filepath.Join(paths.ReposDir, "skills") + string(filepath.Separator)
		if entry.SourceType == "git" && strings.HasPrefix(entry.RepoDir, managedPrefix) {
			if opts.DryRun {
				config.Info("[dry-run] rm -rf %s", entry.RepoDir)
			} else {
				_ = os.RemoveAll(entry.RepoDir)
			}
		}
		if !opts.DryRun {
			delete(reg.Skills, key)
			if err := registry.Save(paths.RegistryFile, reg); err != nil {
				return err
			}
		}
		config.OK("Removed skill repo '%s' (%d skill(s))", key, len(entry.Skills))
		return nil
	}

	// Fallback: unlink a standalone symlink by name.
	agentsLink := filepath.Join(paths.AgentsSkillsDir, query)
	claudeLink := filepath.Join(paths.ClaudeSkillsDir, query)
	if isSymlink(agentsLink) || isSymlink(claudeLink) {
		forceOpts := opts
		forceOpts.Force = true
		unlinkSkill(paths, forceOpts, query, "")
		config.OK("Unlinked skill '%s'", query)
		return nil
	}

	return fmt.Errorf("skill or repo %q not found in registry or global skill directories", query)
}

// Update checks upstream git repositories for tracked skill bundles and re-syncs symlinks.
func Update(paths config.Paths, opts config.Options, query string) error {
	if err := paths.EnsureDirs(); err != nil {
		return err
	}
	reg, err := registry.Load(paths.RegistryFile)
	if err != nil {
		return err
	}

	var keys []string
	if query != "" {
		key := reg.FindSkillKey(query)
		if key == "" {
			return fmt.Errorf("skill repo %q not found in agentctl registry", query)
		}
		keys = []string{key}
	} else {
		for k := range reg.Skills {
			keys = append(keys, k)
		}
		sort.Strings(keys)
	}

	if len(keys) == 0 {
		config.Info("No skills tracked in agentctl registry.")
		return nil
	}

	for _, key := range keys {
		entry := reg.Skills[key]
		if entry.SourceType != "git" {
			config.Info("Skipping '%s' (non-git source)", key)
			continue
		}
		if _, err := os.Stat(filepath.Join(entry.RepoDir, ".git")); err != nil {
			config.Warn("Skipping '%s' (missing git repo at %s)", key, entry.RepoDir)
			continue
		}

		config.Info("Checking updates for skill repo '%s'...", key)
		localHead, upstreamHead, err := registry.GitFetchUpstream(entry.RepoDir)
		if err != nil {
			config.Warn("Failed to fetch '%s': %v", key, err)
			continue
		}
		if localHead == upstreamHead && entry.Commit == upstreamHead {
			config.OK("'%s' is already up to date (%s)", key, shortHash(localHead))
			continue
		}

		config.Info("Update available for '%s': %s -> %s", key, shortHash(localHead), shortHash(upstreamHead))
		if opts.DryRun {
			config.Info("[dry-run] Would pull and re-sync skills for '%s'", key)
			continue
		}

		if err := registry.GitPull(entry.RepoDir); err != nil {
			return err
		}
		newHead, _ := registry.GitHead(entry.RepoDir)

		discovered, err := Discover(entry.RepoDir, entry.IncludeAll, nil)
		if err != nil {
			return err
		}
		var newSkills []string
		for _, s := range discovered {
			if linkSkill(paths, opts, s.Name, s.Dir) {
				newSkills = append(newSkills, s.Name)
			}
		}

		// Clean up obsolete symlinks for skills removed upstream.
		for _, oldName := range entry.Skills {
			if !slices.Contains(newSkills, oldName) {
				unlinkSkill(paths, opts, oldName, entry.RepoDir)
				config.Info("Removed obsolete skill '%s'", oldName)
			}
		}

		entry.Commit = newHead
		entry.Skills = newSkills
		entry.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
		reg.Skills[key] = entry
		if err := registry.Save(paths.RegistryFile, reg); err != nil {
			return err
		}
		config.OK("Updated '%s' -> %s (%d skill(s) synced)", key, shortHash(newHead), len(newSkills))
	}
	return nil
}

func linkSkill(paths config.Paths, opts config.Options, name, srcDir string) bool {
	canonical := filepath.Join(paths.AgentsSkillsDir, name)
	claudeLink := filepath.Join(paths.ClaudeSkillsDir, name)
	realSrc, _ := filepath.EvalSymlinks(srcDir)
	if realSrc == "" {
		realSrc = srcDir
	}

	// 1. Link into ~/.agents/skills/<name> (shared by Codex, AGY, OMP, CommandCode).
	if opts.HasAgent("codex") || opts.HasAgent("agy") || opts.HasAgent("omp") || opts.HasAgent("commandcode") || opts.HasAgent("claude") {
		if !ensureSymlink(canonical, srcDir, realSrc, paths.ReposDir, opts) {
			return false
		}
	}

	// 2. Link into ~/.claude/skills/<name> (Claude Code).
	if opts.HasAgent("claude") {
		ensureSymlink(claudeLink, canonical, realSrc, paths.ReposDir, opts)
	}
	return true
}

func ensureSymlink(linkPath, target, realSrc, reposDir string, opts config.Options) bool {
	if st, err := os.Lstat(linkPath); err == nil {
		if st.Mode()&os.ModeSymlink != 0 {
			curReal, _ := filepath.EvalSymlinks(linkPath)
			if curReal == realSrc {
				return true
			}
			rawDest, _ := os.Readlink(linkPath)
			isManaged := strings.HasPrefix(curReal, reposDir+string(filepath.Separator)) ||
				strings.HasPrefix(rawDest, reposDir+string(filepath.Separator)) ||
				strings.Contains(rawDest, string(filepath.Separator)+".agents"+string(filepath.Separator)+"skills"+string(filepath.Separator)) ||
				strings.Contains(rawDest, string(filepath.Separator)+".agentic"+string(filepath.Separator))
			if !isManaged && !opts.Force {
				config.Warn("Skipping %s: symlink points elsewhere (%s). Use --force to override.", linkPath, rawDest)
				return false
			}
			if opts.DryRun {
				config.Info("[dry-run] relink %s -> %s", linkPath, target)
				return true
			}
			_ = os.Remove(linkPath)
		} else {
			if !opts.Force {
				config.Warn("Skipping %s: already exists and is not managed by agentctl. Use --force to override.", linkPath)
				return false
			}
			if opts.DryRun {
				config.Info("[dry-run] replace %s -> %s", linkPath, target)
				return true
			}
			_ = os.RemoveAll(linkPath)
		}
	}

	if opts.DryRun {
		config.Info("[dry-run] link %s -> %s", linkPath, target)
		return true
	}
	if err := os.Symlink(target, linkPath); err != nil {
		config.Warn("Failed to symlink %s -> %s: %v", linkPath, target, err)
		return false
	}
	return true
}

func unlinkSkill(paths config.Paths, opts config.Options, name, repoDir string) {
	for _, linkPath := range []string{
		filepath.Join(paths.ClaudeSkillsDir, name),
		filepath.Join(paths.AgentsSkillsDir, name),
	} {
		if !isSymlink(linkPath) {
			continue
		}
		dest, _ := os.Readlink(linkPath)
		isManaged := strings.HasPrefix(dest, paths.ReposDir+string(filepath.Separator)) ||
			strings.HasPrefix(dest, paths.AgentsSkillsDir+string(filepath.Separator)) ||
			(repoDir != "" && (dest == repoDir || strings.HasPrefix(dest, repoDir+string(filepath.Separator))))
		if isManaged || opts.Force {
			if opts.DryRun {
				config.Info("[dry-run] unlink %s", linkPath)
			} else {
				_ = os.Remove(linkPath)
			}
		}
	}
}

func isSymlink(path string) bool {
	st, err := os.Lstat(path)
	return err == nil && st.Mode()&os.ModeSymlink != 0
}

func shortHash(h string) string {
	if len(h) > 7 {
		return h[:7]
	}
	return h
}
