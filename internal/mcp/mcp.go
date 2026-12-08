package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/ranggaariq/agentctl/internal/config"
	"github.com/ranggaariq/agentctl/internal/registry"
)

type Spec struct {
	Name    string
	Mode    string // "stdio" | "http"
	Command string
	Args    []string
	URL     string
	Origin  string
	RepoDir string
}

var (
	reHTTP    = regexp.MustCompile(`^https?://`)
	reMCPWord = regexp.MustCompile(`(?m)(^|\s)mcp(\s|$)`)
)

// Resolve determines how to launch an MCP server from a local app name, URL, npm package, or explicit command.
func Resolve(paths config.Paths, opts config.Options, target string) (Spec, error) {
	// 1. Explicit executable passed after `--` (e.g. `agentctl add mcp foo -- /path/to/bin arg1`).
	if len(opts.ExtraArgs) > 0 && !strings.HasPrefix(opts.ExtraArgs[0], "-") {
		first := opts.ExtraArgs[0]
		if strings.ContainsRune(first, os.PathSeparator) {
			return Spec{
				Name:    firstNonEmpty(opts.CustomName, target),
				Mode:    "stdio",
				Command: first,
				Args:    append([]string{}, opts.ExtraArgs[1:]...),
				Origin:  "explicit",
			}, nil
		}
		if resolved, err := exec.LookPath(first); err == nil {
			return Spec{
				Name:    firstNonEmpty(opts.CustomName, target),
				Mode:    "stdio",
				Command: resolved,
				Args:    append([]string{}, opts.ExtraArgs[1:]...),
				Origin:  "explicit",
			}, nil
		}
	}

	// 2. Remote HTTP/HTTPS MCP URL (excluding git repository URLs).
	if reHTTP.MatchString(target) && !registry.IsGitURL(target) {
		host := strings.TrimPrefix(strings.TrimPrefix(target, "https://"), "http://")
		host = strings.Split(host, "/")[0]
		host = strings.TrimPrefix(host, "mcp.")
		slug := strings.Split(host, ".")[0]
		if slug == "" {
			slug = "remote-mcp"
		}
		args := append([]string{"-y", "mcp-remote", target}, opts.ExtraArgs...)
		return Spec{
			Name:    firstNonEmpty(opts.CustomName, slug),
			Mode:    "http",
			URL:     target,
			Command: "npx",
			Args:    args,
			Origin:  "http-url",
		}, nil
	}

	// 3. npm package (@scope/pkg or npm:pkg).
	if strings.HasPrefix(target, "@") || strings.HasPrefix(target, "npm:") {
		pkg := strings.TrimPrefix(target, "npm:")
		base := pkg
		if parts := strings.Split(pkg, "/"); len(parts) > 1 {
			tail := strings.Split(parts[len(parts)-1], "@")[0]
			if tail == "mcp" || tail == "server" || tail == "mcp-server" {
				base = strings.TrimPrefix(parts[0], "@")
			} else {
				base = tail
			}
		} else {
			base = strings.Split(pkg, "@")[0]
		}
		args := append([]string{"-y", pkg}, opts.ExtraArgs...)
		return Spec{
			Name:    firstNonEmpty(opts.CustomName, base),
			Mode:    "stdio",
			Command: "npx",
			Args:    args,
			Origin:  "npm",
		}, nil
	}

	// 4. Local application binary auto-discovery.
	name := firstNonEmpty(opts.CustomName, target)

	// 4a. <name>-cli supporting `mcp` subcommand (e.g., figcraft -> /usr/bin/figcraft-cli mcp).
	if cliBin := findExecutable(paths.HomeDir, target+"-cli"); cliBin != "" && supportsMCPSubcommand(cliBin) {
		return Spec{
			Name:    name,
			Mode:    "stdio",
			Command: cliBin,
			Args:    append([]string{"mcp"}, opts.ExtraArgs...),
			Origin:  "local-cli:" + cliBin,
		}, nil
	}

	// 4b. <name>-mcp or mcp-<name> standalone MCP binary (e.g., graphify -> ~/.local/bin/graphify-mcp).
	if mcpBin := findExecutable(paths.HomeDir, target+"-mcp", "mcp-"+target); mcpBin != "" {
		return Spec{
			Name:    name,
			Mode:    "stdio",
			Command: mcpBin,
			Args:    append([]string{}, opts.ExtraArgs...),
			Origin:  "local-mcp:" + mcpBin,
		}, nil
	}

	// 4c. <name> itself supporting `mcp` subcommand (e.g., cua-driver mcp).
	if directBin := findExecutable(paths.HomeDir, target); directBin != "" && supportsMCPSubcommand(directBin) {
		return Spec{
			Name:    name,
			Mode:    "stdio",
			Command: directBin,
			Args:    append([]string{"mcp"}, opts.ExtraArgs...),
			Origin:  "local-bin:" + directBin,
		}, nil
	}

	// 4d. Existing configuration in any of the JSON agent configs (sync across all agents).
	for _, cf := range []string{paths.ClaudeMCPFile, paths.AgyMCPFile, paths.OmpMCPFile, paths.CommandCodeMCP} {
		if srv, ok := readJSONServer(cf, target); ok && srv.Command != "" {
			return Spec{
				Name:    name,
				Mode:    "stdio",
				Command: srv.Command,
				Args:    append(append([]string{}, srv.Args...), opts.ExtraArgs...),
				Origin:  "imported:" + cf,
			}, nil
		}
	}

	return Spec{}, fmt.Errorf(
		"could not find local MCP app/CLI for %q (checked %s-cli, %s-mcp, %s). Tip: pass a custom command with: agentctl add mcp %s -- <cmd> [args...]",
		target, target, target, target, target,
	)
}

// Add installs/updates an MCP server globally across all selected agents.
func Add(paths config.Paths, opts config.Options, target string) error {
	if target == "" {
		return fmt.Errorf("missing MCP name, local app, URL, or npm package")
	}
	if err := paths.EnsureDirs(); err != nil {
		return err
	}

	var (
		spec Spec
		err  error
	)
	if registry.IsGitURL(target) || registry.IsGitHubShorthand(target) {
		spec, err = prepareGitMCP(paths, opts, target)
	} else {
		spec, err = Resolve(paths, opts, target)
	}
	if err != nil {
		return err
	}

	config.Info("Resolved MCP '%s' (%s): %s %s", spec.Name, spec.Origin, spec.Command, strings.Join(spec.Args, " "))

	envMap := parseEnvs(opts.MCPEnvs)
	var applied []string

	if opts.HasAgent("claude") {
		if err := writeJSONAgent("claude", paths.ClaudeMCPFile, spec, envMap, opts.DryRun); err != nil {
			return err
		}
		applied = append(applied, "claude")
	}
	if opts.HasAgent("codex") {
		if err := writeCodex(spec, opts.MCPEnvs, opts.DryRun); err != nil {
			config.Warn("codex: %v", err)
		} else {
			applied = append(applied, "codex")
		}
	}
	if opts.HasAgent("agy") {
		if err := writeJSONAgent("agy", paths.AgyMCPFile, spec, envMap, opts.DryRun); err != nil {
			return err
		}
		applied = append(applied, "agy")
	}
	if opts.HasAgent("omp") {
		if err := writeJSONAgent("omp", paths.OmpMCPFile, spec, envMap, opts.DryRun); err != nil {
			return err
		}
		applied = append(applied, "omp")
	}
	if opts.HasAgent("commandcode") {
		if err := writeJSONAgent("commandcode", paths.CommandCodeMCP, spec, envMap, opts.DryRun); err != nil {
			return err
		}
		applied = append(applied, "commandcode")
	}

	if !opts.DryRun {
		reg, err := registry.Load(paths.RegistryFile)
		if err != nil {
			return err
		}
		reg.MCPs[spec.Name] = registry.MCPEntry{
			Name:      spec.Name,
			Mode:      spec.Mode,
			Command:   spec.Command,
			Args:      nonNilSlice(spec.Args),
			URL:       spec.URL,
			Origin:    spec.Origin,
			RepoDir:   spec.RepoDir,
			Target:    target,
			ExtraArgs: nonNilSlice(opts.ExtraArgs),
			Envs:      nonNilSlice(opts.MCPEnvs),
			Agents:    applied,
			UpdatedAt: time.Now().UTC().Format(time.RFC3339),
		}
		if err := registry.Save(paths.RegistryFile, reg); err != nil {
			return err
		}
	}

	config.OK("Registered global MCP '%s' across: %s", spec.Name, strings.Join(applied, ", "))
	return nil
}

// Remove deletes an MCP server from all selected agents and cleans up registry/cloned repo.
func Remove(paths config.Paths, opts config.Options, name string) error {
	if name == "" {
		return fmt.Errorf("missing MCP server name to remove")
	}
	if err := paths.EnsureDirs(); err != nil {
		return err
	}

	reg, err := registry.Load(paths.RegistryFile)
	if err != nil {
		return err
	}
	key := reg.FindMCPKey(name)
	targetName := name
	if key != "" {
		targetName = key
	}

	if opts.HasAgent("claude") {
		if err := removeJSONAgent("claude", paths.ClaudeMCPFile, targetName, opts.DryRun); err != nil {
			return err
		}
	}
	if opts.HasAgent("codex") {
		removeCodex(targetName, opts.DryRun)
	}
	if opts.HasAgent("agy") {
		if err := removeJSONAgent("agy", paths.AgyMCPFile, targetName, opts.DryRun); err != nil {
			return err
		}
	}
	if opts.HasAgent("omp") {
		if err := removeJSONAgent("omp", paths.OmpMCPFile, targetName, opts.DryRun); err != nil {
			return err
		}
	}
	if opts.HasAgent("commandcode") {
		if err := removeJSONAgent("commandcode", paths.CommandCodeMCP, targetName, opts.DryRun); err != nil {
			return err
		}
	}

	if key != "" && !opts.DryRun {
		entry := reg.MCPs[key]
		managedPrefix := filepath.Join(paths.ReposDir, "mcps") + string(filepath.Separator)
		if entry.RepoDir != "" && strings.HasPrefix(entry.RepoDir, managedPrefix) {
			_ = os.RemoveAll(entry.RepoDir)
		}
		delete(reg.MCPs, key)
		if err := registry.Save(paths.RegistryFile, reg); err != nil {
			return err
		}
	}

	config.OK("Removed MCP '%s' from: %s", targetName, strings.Join(opts.SelectedAgents, ", "))
	return nil
}

// Update checks git-based MCP repos for upstream changes and re-verifies local/remote MCPs.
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
		key := reg.FindMCPKey(query)
		if key == "" {
			return fmt.Errorf("MCP %q not found in agentctl registry", query)
		}
		keys = []string{key}
	} else {
		for k := range reg.MCPs {
			keys = append(keys, k)
		}
		sort.Strings(keys)
	}

	if len(keys) == 0 {
		config.Info("No MCPs tracked in agentctl registry.")
		return nil
	}

	for _, key := range keys {
		entry := reg.MCPs[key]
		runOpts := opts
		runOpts.CustomName = key
		runOpts.ExtraArgs = append([]string{}, entry.ExtraArgs...)
		runOpts.MCPEnvs = append([]string{}, entry.Envs...)

		if strings.HasPrefix(entry.Origin, "git:") && entry.RepoDir != "" {
			config.Info("Checking updates for git MCP '%s'...", key)
			localHead, upstreamHead, err := registry.GitFetchUpstream(entry.RepoDir)
			if err != nil {
				config.Warn("Failed to fetch MCP '%s': %v", key, err)
				continue
			}
			if localHead == upstreamHead {
				config.OK("MCP '%s' is up to date (%s)", key, localHead[:min(7, len(localHead))])
				continue
			}
			if err := Add(paths, runOpts, entry.Target); err != nil {
				return err
			}
		} else {
			config.Info("Re-verifying MCP '%s' (%s)...", key, entry.Origin)
			if err := Add(paths, runOpts, entry.Target); err != nil {
				return err
			}
		}
	}
	return nil
}

func prepareGitMCP(paths config.Paths, opts config.Options, rawURL string) (Spec, error) {
	url := registry.NormalizeGitURL(rawURL)
	slug := firstNonEmpty(opts.CustomName, registry.RepoSlug(url))
	repoDir := filepath.Join(paths.ReposDir, "mcps", slug)

	if st, err := os.Stat(filepath.Join(repoDir, ".git")); err == nil && st.IsDir() {
		config.Info("Updating MCP repo at %s...", repoDir)
		if !opts.DryRun {
			if err := registry.GitPull(repoDir); err != nil {
				return Spec{}, err
			}
		}
	} else {
		config.Info("Cloning MCP repo %s -> %s", url, repoDir)
		if !opts.DryRun {
			if err := registry.GitClone(url, repoDir); err != nil {
				return Spec{}, err
			}
		}
	}

	pkgPath := filepath.Join(repoDir, "package.json")
	if raw, err := os.ReadFile(pkgPath); err == nil {
		var pkg map[string]any
		if json.Unmarshal(raw, &pkg) == nil {
			if !opts.DryRun {
				if _, err := os.Stat(filepath.Join(repoDir, "node_modules")); err != nil {
					cmd := exec.Command("npm", "install", "--silent")
					cmd.Dir = repoDir
					_ = cmd.Run()
				}
				if scripts, ok := pkg["scripts"].(map[string]any); ok {
					if _, hasBuild := scripts["build"]; hasBuild {
						cmd := exec.Command("npm", "run", "build", "--silent")
						cmd.Dir = repoDir
						_ = cmd.Run()
					}
				}
			}
			var entry string
			switch b := pkg["bin"].(type) {
			case string:
				entry = filepath.Join(repoDir, b)
			case map[string]any:
				for _, v := range b {
					if s, ok := v.(string); ok {
						entry = filepath.Join(repoDir, s)
						break
					}
				}
			}
			if entry == "" {
				if m, ok := pkg["main"].(string); ok && m != "" {
					entry = filepath.Join(repoDir, m)
				}
			}
			if entry != "" {
				absEntry, _ := filepath.Abs(entry)
				return Spec{
					Name:    slug,
					Mode:    "stdio",
					Command: "node",
					Args:    append([]string{absEntry}, opts.ExtraArgs...),
					Origin:  "git:" + url,
					RepoDir: repoDir,
				}, nil
			}
		}
	}

	if _, err := os.Stat(filepath.Join(repoDir, "pyproject.toml")); err == nil {
		return Spec{
			Name:    slug,
			Mode:    "stdio",
			Command: "uv",
			Args:    append([]string{"--directory", repoDir, "run", slug}, opts.ExtraArgs...),
			Origin:  "git:" + url,
			RepoDir: repoDir,
		}, nil
	}

	return Spec{}, fmt.Errorf("could not detect runnable entrypoint for MCP repo %q; pass custom command after '--'", rawURL)
}

// WriteAgent writes a single MCP server spec to the named agent's global config.
func WriteAgent(paths config.Paths, agent string, spec Spec, envMap map[string]string, dryRun bool) error {
	switch agent {
	case "claude":
		return writeJSONAgent("claude", paths.ClaudeMCPFile, spec, envMap, dryRun)
	case "codex":
		var envPairs []string
		for k, v := range envMap {
			envPairs = append(envPairs, k+"="+v)
		}
		sort.Strings(envPairs)
		return writeCodex(spec, envPairs, dryRun)
	case "agy":
		return writeJSONAgent("agy", paths.AgyMCPFile, spec, envMap, dryRun)
	case "omp":
		return writeJSONAgent("omp", paths.OmpMCPFile, spec, envMap, dryRun)
	case "commandcode":
		return writeJSONAgent("commandcode", paths.CommandCodeMCP, spec, envMap, dryRun)
	default:
		return fmt.Errorf("unknown agent %q", agent)
	}
}

func writeJSONAgent(agent, cfgPath string, spec Spec, envMap map[string]string, dryRun bool) error {
	entry := buildAgentEntry(agent, spec, envMap)
	if dryRun {
		b, _ := json.Marshal(entry)
		config.Info("[dry-run] %s: set mcpServers.%s in %s -> %s", agent, spec.Name, cfgPath, string(b))
		return nil
	}

	root := make(map[string]any)
	if raw, err := os.ReadFile(cfgPath); err == nil && len(strings.TrimSpace(string(raw))) > 0 {
		if err := json.Unmarshal(raw, &root); err != nil {
			return fmt.Errorf("parse %s: %w", cfgPath, err)
		}
	}

	servers, ok := root["mcpServers"].(map[string]any)
	if !ok || servers == nil {
		servers = make(map[string]any)
		root["mcpServers"] = servers
	}
	servers[spec.Name] = entry

	out, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return err
	}
	out = append(out, '\n')
	return registry.WriteFileAtomic(cfgPath, out, 0o600)
}

func removeJSONAgent(agent, cfgPath, name string, dryRun bool) error {
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return nil
	}
	root := make(map[string]any)
	if err := json.Unmarshal(raw, &root); err != nil {
		return fmt.Errorf("parse %s: %w", cfgPath, err)
	}
	servers, ok := root["mcpServers"].(map[string]any)
	if !ok {
		return nil
	}
	if _, exists := servers[name]; !exists {
		return nil
	}
	if dryRun {
		config.Info("[dry-run] %s: remove mcpServers.%s from %s", agent, name, cfgPath)
		return nil
	}
	delete(servers, name)
	out, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return err
	}
	out = append(out, '\n')
	return registry.WriteFileAtomic(cfgPath, out, 0o600)
}

func buildAgentEntry(agent string, spec Spec, envMap map[string]string) map[string]any {
	args := nonNilSlice(spec.Args)
	switch agent {
	case "claude":
		env := envMap
		if env == nil {
			env = map[string]string{}
		}
		return map[string]any{
			"type":    "stdio",
			"command": spec.Command,
			"args":    args,
			"env":     env,
		}
	case "agy":
		m := map[string]any{
			"command":  spec.Command,
			"args":     args,
			"disabled": false,
		}
		if len(envMap) > 0 {
			m["env"] = envMap
		}
		return m
	case "omp":
		m := map[string]any{
			"type":    "stdio",
			"command": spec.Command,
			"args":    args,
		}
		if len(envMap) > 0 {
			m["env"] = envMap
		}
		return m
	case "commandcode":
		if spec.Mode == "http" && spec.URL != "" {
			return map[string]any{
				"transport": "http",
				"enabled":   true,
				"url":       spec.URL,
			}
		}
		m := map[string]any{
			"transport": "stdio",
			"enabled":   true,
			"command":   spec.Command,
			"args":      args,
		}
		if len(envMap) > 0 {
			m["env"] = envMap
		}
		return m
	default:
		return map[string]any{"command": spec.Command, "args": args}
	}
}

func writeCodex(spec Spec, envs []string, dryRun bool) error {
	if _, err := exec.LookPath("codex"); err != nil {
		return fmt.Errorf("codex CLI not found in PATH — skipped")
	}
	args := []string{"mcp", "add", spec.Name}
	for _, kv := range envs {
		args = append(args, "--env", kv)
	}
	args = append(args, "--", spec.Command)
	args = append(args, spec.Args...)

	if dryRun {
		config.Info("[dry-run] codex: codex %s", strings.Join(args, " "))
		return nil
	}
	_ = exec.Command("codex", "mcp", "remove", spec.Name).Run()
	out, err := exec.Command("codex", args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("codex mcp add failed: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func removeCodex(name string, dryRun bool) {
	if _, err := exec.LookPath("codex"); err != nil {
		return
	}
	if dryRun {
		config.Info("[dry-run] codex: codex mcp remove %s", name)
		return
	}
	_ = exec.Command("codex", "mcp", "remove", name).Run()
}

type jsonServer struct {
	Command string   `json:"command"`
	Args    []string `json:"args"`
}

func readJSONServer(cfgPath, name string) (jsonServer, bool) {
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		return jsonServer{}, false
	}
	var doc struct {
		MCPServers map[string]jsonServer `json:"mcpServers"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		return jsonServer{}, false
	}
	srv, ok := doc.MCPServers[name]
	return srv, ok
}

func findExecutable(home string, names ...string) string {
	extraDirs := []string{"/usr/bin", "/usr/local/bin", filepath.Join(home, ".local", "bin")}
	for _, name := range names {
		if p, err := exec.LookPath(name); err == nil {
			return p
		}
		for _, dir := range extraDirs {
			cand := filepath.Join(dir, name)
			if st, err := os.Stat(cand); err == nil && !st.IsDir() && st.Mode()&0o111 != 0 {
				return cand
			}
		}
	}
	return ""
}

func supportsMCPSubcommand(binPath string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, _ := exec.CommandContext(ctx, binPath, "--help").CombinedOutput()
	if reMCPWord.Match(out) {
		return true
	}
	ctx2, cancel2 := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel2()
	return exec.CommandContext(ctx2, binPath, "mcp", "--help").Run() == nil
}

func parseEnvs(pairs []string) map[string]string {
	m := make(map[string]string)
	for _, kv := range pairs {
		if k, v, ok := strings.Cut(kv, "="); ok && k != "" {
			m[k] = v
		}
	}
	return m
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func nonNilSlice(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
