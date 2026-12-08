package inspect

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strings"

	"github.com/ranggaariq/agentctl/internal/config"
	"github.com/ranggaariq/agentctl/internal/registry"
)

var reCodexMCP = regexp.MustCompile(`(?m)^\[mcp_servers\.["']?([A-Za-z0-9_-]+)["']?\]`)

// List displays tracked skills, plugins, and global MCP servers across all 5 agents.
func List(paths config.Paths, filterType string) error {
	if err := paths.EnsureDirs(); err != nil {
		return err
	}
	reg, err := registry.Load(paths.RegistryFile)
	if err != nil {
		return err
	}

	if filterType == "" || filterType == "skill" {
		printSkills(reg)
	}
	if filterType == "" || filterType == "mcp" {
		printMCPs(paths, reg)
	}
	if filterType == "" || filterType == "plugin" {
		printPlugins(reg)
	}
	return nil
}

// Status prints detected agent CLIs and global config paths.
func Status(paths config.Paths) error {
	if err := paths.EnsureDirs(); err != nil {
		return err
	}
	fmt.Printf("%s\n", config.Bold("agentctl v"+config.Version))
	fmt.Printf("Registry: %s\n", paths.RegistryFile)
	fmt.Printf("Skills:   %s (shared) + %s (Claude)\n\n", paths.AgentsSkillsDir, paths.ClaudeSkillsDir)

	fmt.Println(config.Bold("Detected Agents:"))
	agents := []struct {
		label string
		bin   string
		cfg   string
	}{
		{"claude", "claude", paths.ClaudeMCPFile},
		{"codex", "codex", paths.CodexConfigFile},
		{"agy", "agy", paths.AgyMCPFile},
		{"omp", "omp", paths.OmpMCPFile},
		{"commandcode", "command-code", paths.CommandCodeMCP},
	}

	for _, a := range agents {
		var statusStr string
		if p, err := exec.LookPath(a.bin); err == nil {
			statusStr = fmt.Sprintf("%s (%s)", config.Green("installed"), p)
		} else {
			statusStr = config.Yellow("not in PATH")
		}
		fmt.Printf("  %-12s %s\n               mcp config: %s\n", a.label, statusStr, a.cfg)
	}
	return nil
}

func printSkills(reg *registry.Registry) {
	fmt.Println("=== Managed Skill Repos ===")
	if len(reg.Skills) == 0 {
		fmt.Println("  (none tracked by agentctl yet)")
		fmt.Println()
		return
	}
	keys := sortedKeys(reg.Skills)
	for _, k := range keys {
		e := reg.Skills[k]
		rev := "local"
		if len(e.Commit) >= 7 {
			rev = e.Commit[:7]
		} else if e.Commit != "" {
			rev = e.Commit
		}
		fmt.Printf("  - %s [%s] (%d skills) -> %s\n", k, rev, len(e.Skills), e.Source)
		if len(e.Skills) > 0 {
			fmt.Printf("    skills: %s\n", strings.Join(e.Skills, ", "))
		}
	}
	fmt.Println()
}

func printPlugins(reg *registry.Registry) {
	fmt.Println("=== Managed Plugins ===")
	if len(reg.Plugins) == 0 {
		fmt.Println("  (none tracked by agentctl yet)")
		fmt.Println()
		return
	}
	keys := sortedKeys(reg.Plugins)
	for _, k := range keys {
		e := reg.Plugins[k]
		rev := "local"
		if len(e.Commit) >= 7 {
			rev = e.Commit[:7]
		} else if e.Commit != "" {
			rev = e.Commit
		}
		fmt.Printf("  - %s [%s] -> %s\n", k, rev, e.Source)
	}
	fmt.Println()
}

func printMCPs(paths config.Paths, reg *registry.Registry) {
	fmt.Println("=== Global MCP Servers Across Agents ===")
	byAgent := map[string]map[string]bool{
		"claude":      readJSONMCPKeys(paths.ClaudeMCPFile),
		"codex":       readCodexMCPKeys(paths.CodexConfigFile),
		"agy":         readJSONMCPKeys(paths.AgyMCPFile),
		"omp":         readJSONMCPKeys(paths.OmpMCPFile),
		"commandcode": readJSONMCPKeys(paths.CommandCodeMCP),
	}

	allNamesSet := make(map[string]bool)
	for _, m := range byAgent {
		for k := range m {
			allNamesSet[k] = true
		}
	}
	if len(allNamesSet) == 0 {
		fmt.Println("  (none configured)")
		fmt.Println()
		return
	}

	names := sortedKeys(allNamesSet)
	for _, name := range names {
		var present []string
		for _, a := range config.AllAgents {
			if byAgent[a][name] {
				present = append(present, a)
			}
		}
		tag := ""
		if _, tracked := reg.MCPs[name]; tracked {
			tag = " [agentctl]"
		}
		fmt.Printf("  - %s%s: %s\n", name, tag, strings.Join(present, ", "))
	}
	fmt.Println()
}

func readJSONMCPKeys(path string) map[string]bool {
	out := make(map[string]bool)
	raw, err := os.ReadFile(path)
	if err != nil {
		return out
	}
	var doc struct {
		MCPServers map[string]any `json:"mcpServers"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		return out
	}
	for k := range doc.MCPServers {
		out[k] = true
	}
	return out
}

func readCodexMCPKeys(path string) map[string]bool {
	out := make(map[string]bool)
	raw, err := os.ReadFile(path)
	if err != nil {
		return out
	}
	for _, m := range reCodexMCP.FindAllStringSubmatch(string(raw), -1) {
		if len(m) == 2 {
			out[m[1]] = true
		}
	}
	return out
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
