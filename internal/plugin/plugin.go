package plugin

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/ranggaariq/agentctl/internal/config"
	"github.com/ranggaariq/agentctl/internal/registry"
)

type ManifestInfo struct {
	Marketplace string
	Plugins     []string
}

// Inspect inspects .claude-plugin/marketplace.json, .claude-plugin/plugin.json, or plugin.json.
func Inspect(repoDir string) ManifestInfo {
	var info ManifestInfo

	mpPath := filepath.Join(repoDir, ".claude-plugin", "marketplace.json")
	if raw, err := os.ReadFile(mpPath); err == nil {
		var mp struct {
			Name    string `json:"name"`
			Plugins []struct {
				Name string `json:"name"`
			} `json:"plugins"`
		}
		if json.Unmarshal(raw, &mp) == nil {
			info.Marketplace = mp.Name
			for _, p := range mp.Plugins {
				if p.Name != "" {
					info.Plugins = append(info.Plugins, p.Name)
				}
			}
		}
	}

	if len(info.Plugins) == 0 {
		for _, candidate := range []string{
			filepath.Join(repoDir, ".claude-plugin", "plugin.json"),
			filepath.Join(repoDir, "plugin.json"),
		} {
			if raw, err := os.ReadFile(candidate); err == nil {
				var p struct {
					Name string `json:"name"`
				}
				if json.Unmarshal(raw, &p) == nil && p.Name != "" {
					info.Plugins = append(info.Plugins, p.Name)
					break
				}
			}
		}
	}

	if len(info.Plugins) == 0 {
		info.Plugins = []string{filepath.Base(repoDir)}
	}
	return info
}

// Add clones/pulls a plugin repository and installs it across all selected agents.
func Add(paths config.Paths, opts config.Options, rawTarget string) error {
	if rawTarget == "" {
		return fmt.Errorf("missing plugin Git URL, owner/repo, or local path")
	}
	if err := paths.EnsureDirs(); err != nil {
		return err
	}

	var sourceType, sourceURL, ghRepo, slug, repoDir, commit string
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
		ghRepo = registry.GitHubRepoFromURL(rawTarget)
		slug = opts.CustomName
		if slug == "" {
			slug = registry.RepoSlug(sourceURL)
		}
		repoDir = filepath.Join(paths.ReposDir, "plugins", slug)

		if st, err := os.Stat(filepath.Join(repoDir, ".git")); err == nil && st.IsDir() {
			config.Info("Plugin repo already cloned — pulling latest...")
			if !opts.DryRun {
				if err := registry.GitPull(repoDir); err != nil {
					return err
				}
			}
		} else {
			config.Info("Cloning plugin %s -> %s", sourceURL, repoDir)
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
		return fmt.Errorf("invalid plugin target %q: provide a Git URL, GitHub owner/repo, or local directory", rawTarget)
	}

	if opts.DryRun {
		if _, err := os.Stat(repoDir); err != nil {
			config.Info("[dry-run] Would clone %s and install plugin across agents.", sourceURL)
			return nil
		}
	}

	meta := Inspect(repoDir)
	primaryName := opts.CustomName
	if primaryName == "" {
		primaryName = meta.Plugins[0]
	}

	mpLabel := ""
	if meta.Marketplace != "" {
		mpLabel = fmt.Sprintf(" (marketplace: %s)", meta.Marketplace)
	}
	config.Info("Detected plugin(s): %s%s", strings.Join(meta.Plugins, ", "), mpLabel)

	// 1. Claude Code
	if opts.HasAgent("claude") && hasBin("claude") {
		if meta.Marketplace != "" && sourceURL != "" {
			if opts.DryRun {
				config.Info("[dry-run] claude: plugin marketplace add %s && plugin install %s@%s", sourceURL, primaryName, meta.Marketplace)
			} else {
				_ = exec.Command("claude", "plugin", "marketplace", "add", sourceURL).Run()
				for _, p := range meta.Plugins {
					id := p + "@" + meta.Marketplace
					if err := exec.Command("claude", "plugin", "install", id).Run(); err == nil {
						config.OK("claude: installed %s", id)
					} else {
						config.Warn("claude: could not install %s", id)
					}
				}
			}
		} else {
			config.Warn("claude: repo has no .claude-plugin/marketplace.json — skipping Claude marketplace install")
		}
	}

	// 2. Codex
	if opts.HasAgent("codex") && hasBin("codex") {
		if meta.Marketplace != "" && ghRepo != "" {
			if opts.DryRun {
				config.Info("[dry-run] codex: plugin marketplace add %s && plugin add %s@%s", ghRepo, primaryName, meta.Marketplace)
			} else {
				_ = exec.Command("codex", "plugin", "marketplace", "add", ghRepo).Run()
				for _, p := range meta.Plugins {
					id := p + "@" + meta.Marketplace
					if err := exec.Command("codex", "plugin", "add", id).Run(); err == nil {
						config.OK("codex: installed %s", id)
					} else {
						config.Warn("codex: could not install %s", id)
					}
				}
			}
		} else {
			config.Warn("codex: requires GitHub marketplace repo — skipping Codex plugin install")
		}
	}

	// 3. AGY (Antigravity)
	if opts.HasAgent("agy") {
		agyDest := filepath.Join(paths.AgyPluginsDir, primaryName)
		if opts.DryRun {
			config.Info("[dry-run] agy: link %s -> %s", agyDest, repoDir)
		} else {
			_ = os.MkdirAll(paths.AgyPluginsDir, 0o755)
			_ = os.Remove(agyDest)
			if err := os.Symlink(repoDir, agyDest); err == nil {
				config.OK("agy: linked plugin -> %s", agyDest)
			} else {
				config.Warn("agy: failed to link plugin: %v", err)
			}
		}
	}

	// 4. OMP
	if opts.HasAgent("omp") && hasBin("omp") {
		if opts.DryRun {
			config.Info("[dry-run] omp: plugin install %s", repoDir)
		} else if err := exec.Command("omp", "plugin", "install", repoDir).Run(); err == nil {
			config.OK("omp: installed %s", primaryName)
		} else {
			config.Warn("omp: plugin format not natively supported by omp plugin install")
		}
	}

	// 5. CommandCode
	if opts.HasAgent("commandcode") && hasBin("command-code") {
		if opts.DryRun {
			config.Info("[dry-run] commandcode: command-code plugins add %s", repoDir)
		} else if err := exec.Command("command-code", "plugins", "add", repoDir).Run(); err == nil {
			config.OK("commandcode: installed %s", primaryName)
		} else {
			config.Warn("commandcode: could not install plugin from %s", repoDir)
		}
	}

	if !opts.DryRun {
		reg, err := registry.Load(paths.RegistryFile)
		if err != nil {
			return err
		}
		reg.Plugins[slug] = registry.PluginEntry{
			Name:        primaryName,
			SourceType:  sourceType,
			Source:      sourceURL,
			GitHubRepo:  ghRepo,
			RepoDir:     repoDir,
			Commit:      commit,
			Marketplace: meta.Marketplace,
			Plugins:     meta.Plugins,
			UpdatedAt:   time.Now().UTC().Format(time.RFC3339),
		}
		if err := registry.Save(paths.RegistryFile, reg); err != nil {
			return err
		}
	}

	config.OK("Plugin '%s' tracked as '%s'", primaryName, slug)
	return nil
}

// Remove uninstalls a tracked plugin from all selected agents and cleans up local state.
func Remove(paths config.Paths, opts config.Options, query string) error {
	if query == "" {
		return fmt.Errorf("missing plugin name or slug to remove")
	}
	if err := paths.EnsureDirs(); err != nil {
		return err
	}

	reg, err := registry.Load(paths.RegistryFile)
	if err != nil {
		return err
	}
	key := reg.FindPluginKey(query)
	if key == "" {
		return fmt.Errorf("plugin %q not found in agentctl registry", query)
	}
	entry := reg.Plugins[key]

	if opts.HasAgent("claude") && hasBin("claude") && entry.Marketplace != "" {
		for _, p := range entry.Plugins {
			id := p + "@" + entry.Marketplace
			if opts.DryRun {
				config.Info("[dry-run] claude plugin uninstall %s", id)
			} else {
				_ = exec.Command("claude", "plugin", "uninstall", id).Run()
			}
		}
	}
	if opts.HasAgent("codex") && hasBin("codex") && entry.Marketplace != "" {
		for _, p := range entry.Plugins {
			id := p + "@" + entry.Marketplace
			if opts.DryRun {
				config.Info("[dry-run] codex plugin remove %s", id)
			} else {
				_ = exec.Command("codex", "plugin", "remove", id).Run()
			}
		}
	}
	if opts.HasAgent("agy") {
		agyDest := filepath.Join(paths.AgyPluginsDir, entry.Name)
		if st, err := os.Lstat(agyDest); err == nil && st.Mode()&os.ModeSymlink != 0 {
			if opts.DryRun {
				config.Info("[dry-run] rm %s", agyDest)
			} else {
				_ = os.Remove(agyDest)
			}
		}
	}
	if opts.HasAgent("omp") && hasBin("omp") {
		if opts.DryRun {
			config.Info("[dry-run] omp plugin uninstall %s", entry.Name)
		} else {
			_ = exec.Command("omp", "plugin", "uninstall", entry.Name).Run()
		}
	}
	if opts.HasAgent("commandcode") && hasBin("command-code") {
		if opts.DryRun {
			config.Info("[dry-run] command-code plugins remove %s", entry.Name)
		} else {
			_ = exec.Command("command-code", "plugins", "remove", entry.Name).Run()
		}
	}

	managedPrefix := filepath.Join(paths.ReposDir, "plugins") + string(filepath.Separator)
	if entry.SourceType == "git" && strings.HasPrefix(entry.RepoDir, managedPrefix) {
		if !opts.DryRun {
			_ = os.RemoveAll(entry.RepoDir)
		}
	}
	if !opts.DryRun {
		delete(reg.Plugins, key)
		if err := registry.Save(paths.RegistryFile, reg); err != nil {
			return err
		}
	}
	config.OK("Removed plugin '%s' (%s)", entry.Name, key)
	return nil
}

// Update checks upstream git repositories for tracked plugins and re-syncs if updated.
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
		key := reg.FindPluginKey(query)
		if key == "" {
			return fmt.Errorf("plugin %q not found in agentctl registry", query)
		}
		keys = []string{key}
	} else {
		for k := range reg.Plugins {
			keys = append(keys, k)
		}
		sort.Strings(keys)
	}

	if len(keys) == 0 {
		config.Info("No plugins tracked in agentctl registry.")
		return nil
	}

	for _, key := range keys {
		entry := reg.Plugins[key]
		if entry.SourceType != "git" {
			config.Info("Skipping plugin '%s' (non-git source)", key)
			continue
		}
		config.Info("Checking updates for plugin '%s'...", key)
		localHead, upstreamHead, err := registry.GitFetchUpstream(entry.RepoDir)
		if err != nil {
			config.Warn("Failed to fetch plugin '%s': %v", key, err)
			continue
		}
		if localHead == upstreamHead && entry.Commit == upstreamHead {
			config.OK("Plugin '%s' is already up to date (%s)", key, localHead[:min(7, len(localHead))])
			continue
		}
		config.Info("Updating plugin '%s': %s -> %s", key, localHead[:min(7, len(localHead))], upstreamHead[:min(7, len(upstreamHead))])
		runOpts := opts
		runOpts.CustomName = key
		if err := Add(paths, runOpts, entry.Source); err != nil {
			return err
		}
	}
	return nil
}

func hasBin(name string) bool {
	_, err := exec.LookPath(name)
	return err == nil
}
