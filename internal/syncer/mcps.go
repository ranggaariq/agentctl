package syncer

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/ranggaariq/agentctl/internal/config"
	"github.com/ranggaariq/agentctl/internal/mcp"
)

type mcpCandidate struct {
	Agent   string
	Spec    mcp.Spec
	Env     map[string]string
	ModTime time.Time
}

type MCPSyncSummary struct {
	TotalMCPs int
	Synced    int
	AlreadyOK int
	Skipped   int
}

// Built-in agent-internal MCP servers that should not be replicated to other agents.
var defaultIgnoredMCPs = map[string]bool{
	"node_repl": true,
}

// SyncMCPs inspects MCP servers configured across all 5 agents and replicates
// missing entries so every selected agent has the unified global MCP set.
func SyncMCPs(paths config.Paths, opts config.Options) (MCPSyncSummary, error) {
	if err := paths.EnsureDirs(); err != nil {
		return MCPSyncSummary{}, err
	}

	discovered := make(map[string]map[string]mcpCandidate)
	addCand := func(name string, c mcpCandidate) {
		if discovered[name] == nil {
			discovered[name] = make(map[string]mcpCandidate)
		}
		discovered[name][c.Agent] = c
	}

	for _, pair := range []struct{ agent, path string }{
		{"claude", paths.ClaudeMCPFile},
		{"agy", paths.AgyMCPFile},
		{"omp", paths.OmpMCPFile},
		{"commandcode", paths.CommandCodeMCP},
	} {
		for name, cand := range readJSONAgentMCPs(pair.agent, pair.path) {
			addCand(name, cand)
		}
	}
	for name, cand := range readCodexTOMLMCPs(paths.CodexConfigFile) {
		addCand(name, cand)
	}

	names := make([]string, 0, len(discovered))
	for name := range discovered {
		names = append(names, name)
	}
	sort.Strings(names)

	excludeSet := make(map[string]bool, len(opts.Exclude))
	for _, ex := range opts.Exclude {
		excludeSet[strings.TrimSpace(ex)] = true
	}

	summary := MCPSyncSummary{TotalMCPs: len(names)}

	for _, name := range names {
		if defaultIgnoredMCPs[name] || excludeSet[name] {
			summary.Skipped++
			continue
		}

		byAgent := discovered[name]
		var missing []string
		for _, agent := range opts.SelectedAgents {
			if _, ok := byAgent[agent]; !ok || opts.Force {
				missing = append(missing, agent)
			}
		}

		if len(missing) == 0 {
			summary.AlreadyOK++
			continue
		}

		winner := pickMCPWinner(byAgent, opts.PreferAgent)
		if winner.Spec.Command == "" && winner.Spec.URL == "" {
			summary.Skipped++
			continue
		}
		if winner.Spec.Command == "" && winner.Spec.URL != "" {
			winner.Spec.Command = "npx"
			winner.Spec.Args = []string{"-y", "mcp-remote", winner.Spec.URL}
		}

		var targets []string
		for _, agent := range missing {
			if agent == winner.Agent && !opts.Force {
				continue
			}
			if err := mcp.WriteAgent(paths, agent, winner.Spec, winner.Env, opts.DryRun); err != nil {
				config.Warn("sync mcp %q -> %s: %v", name, agent, err)
				continue
			}
			targets = append(targets, agent)
		}

		if len(targets) > 0 {
			summary.Synced++
			if opts.DryRun {
				config.Info("[dry-run] mcp   %-28s from %s -> %s", name, winner.Agent, strings.Join(targets, ", "))
			} else {
				config.OK("Synced MCP '%s' (from %s) -> %s", name, winner.Agent, strings.Join(targets, ", "))
			}
		}
	}

	if summary.Synced == 0 {
		config.OK("MCP servers already in sync (%d checked, %d skipped)", summary.TotalMCPs, summary.Skipped)
	} else if opts.DryRun {
		config.Info("[dry-run] MCP sync plan: %d to sync, %d already OK, %d skipped",
			summary.Synced, summary.AlreadyOK, summary.Skipped)
	} else {
		config.OK("Synced %d MCP server(s) (%d already OK, %d skipped)",
			summary.Synced, summary.AlreadyOK, summary.Skipped)
	}

	return summary, nil
}

func pickMCPWinner(byAgent map[string]mcpCandidate, preferAgent string) mcpCandidate {
	if preferAgent != "" {
		pref := strings.ToLower(strings.TrimSpace(preferAgent))
		if c, ok := byAgent[pref]; ok {
			return c
		}
	}

	cands := make([]mcpCandidate, 0, len(byAgent))
	for _, c := range byAgent {
		cands = append(cands, c)
	}
	sort.SliceStable(cands, func(i, j int) bool {
		// Prefer stdio command configs over URL-only configs for broad compatibility.
		iHasCmd := cands[i].Spec.Command != ""
		jHasCmd := cands[j].Spec.Command != ""
		if iHasCmd != jHasCmd {
			return iHasCmd
		}
		if !cands[i].ModTime.Equal(cands[j].ModTime) {
			return cands[i].ModTime.After(cands[j].ModTime)
		}
		return cands[i].Agent < cands[j].Agent
	})
	return cands[0]
}

func readJSONAgentMCPs(agent, path string) map[string]mcpCandidate {
	out := make(map[string]mcpCandidate)
	st, err := os.Stat(path)
	if err != nil {
		return out
	}
	raw, err := os.ReadFile(path)
	if err != nil || len(strings.TrimSpace(string(raw))) == 0 {
		return out
	}
	var doc struct {
		MCPServers map[string]struct {
			Command string            `json:"command"`
			Args    []string          `json:"args"`
			URL     string            `json:"url"`
			Env     map[string]string `json:"env"`
		} `json:"mcpServers"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		return out
	}
	for name, srv := range doc.MCPServers {
		mode := "stdio"
		if srv.URL != "" && srv.Command == "" {
			mode = "http"
		}
		out[name] = mcpCandidate{
			Agent: agent,
			Spec: mcp.Spec{
				Name:    name,
				Mode:    mode,
				Command: srv.Command,
				Args:    srv.Args,
				URL:     srv.URL,
				Origin:  "sync:" + agent,
			},
			Env:     srv.Env,
			ModTime: st.ModTime(),
		}
	}
	return out
}

var (
	reTOMLSection = regexp.MustCompile(`^\s*\[([^\]]+)\]\s*$`)
	reTOMLKV      = regexp.MustCompile(`^\s*([A-Za-z0-9_-]+)\s*=\s*(.+?)\s*$`)
	reTOMLString  = regexp.MustCompile(`"((?:[^"\\]|\\.)*)"`)
)

func readCodexTOMLMCPs(path string) map[string]mcpCandidate {
	out := make(map[string]mcpCandidate)
	st, err := os.Stat(path)
	if err != nil {
		return out
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return out
	}

	var curName string
	for _, line := range strings.Split(string(raw), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if m := reTOMLSection.FindStringSubmatch(trimmed); len(m) == 2 {
			sec := strings.TrimSpace(m[1])
			if strings.HasPrefix(sec, "mcp_servers.") {
				rest := strings.TrimPrefix(sec, "mcp_servers.")
				// Skip nested tables like mcp_servers.foo.env
				if !strings.Contains(rest, ".") {
					curName = strings.Trim(rest, `"'`)
					if _, exists := out[curName]; !exists {
						out[curName] = mcpCandidate{
							Agent: "codex",
							Spec: mcp.Spec{
								Name:   curName,
								Mode:   "stdio",
								Origin: "sync:codex",
							},
							ModTime: st.ModTime(),
						}
					}
					continue
				}
			}
			curName = ""
			continue
		}
		if curName == "" {
			continue
		}
		if m := reTOMLKV.FindStringSubmatch(trimmed); len(m) == 3 {
			key, val := m[1], m[2]
			cand := out[curName]
			switch key {
			case "command":
				if sm := reTOMLString.FindStringSubmatch(val); len(sm) == 2 {
					cand.Spec.Command = sm[1]
				}
			case "url":
				if sm := reTOMLString.FindStringSubmatch(val); len(sm) == 2 {
					cand.Spec.URL = sm[1]
					if cand.Spec.Command == "" {
						cand.Spec.Mode = "http"
					}
				}
			case "args":
				for _, sm := range reTOMLString.FindAllStringSubmatch(val, -1) {
					if len(sm) == 2 {
						cand.Spec.Args = append(cand.Spec.Args, sm[1])
					}
				}
			}
			out[curName] = cand
		}
	}
	return out
}

// SyncAll runs both skill and MCP synchronization.
func SyncAll(paths config.Paths, opts config.Options) error {
	if _, err := SyncSkills(paths, opts); err != nil {
		return err
	}
	if _, err := SyncMCPs(paths, opts); err != nil {
		return fmt.Errorf("sync mcps: %w", err)
	}
	return nil
}
