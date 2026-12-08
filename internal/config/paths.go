package config

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const Version = "1.0.0"

var AllAgents = []string{"claude", "codex", "agy", "omp", "commandcode"}

// Paths holds all global user-level paths for supported AI agents.
type Paths struct {
	HomeDir              string
	StateDir             string
	ReposDir             string
	BackupsDir           string
	RegistryFile         string
	AgentsSkillsDir      string // Read natively by Codex, AGY, OMP, CommandCode
	ClaudeSkillsDir      string // Read natively by Claude Code
	CodexSkillsDir       string
	AgySkillsDir         string
	AgyCLISkillsDir      string
	OmpSkillsDir         string
	CommandCodeSkillsDir string
	ClaudeMCPFile        string
	CodexConfigFile      string
	AgyMCPFile           string
	OmpMCPFile           string
	CommandCodeMCP       string
	AgyPluginsDir        string
}

// Options holds parsed CLI flags for a single invocation.
type Options struct {
	DryRun           bool
	Force            bool
	IncludeAllSkills bool
	CustomName       string
	PreferAgent      string
	SelectedAgents   []string
	FilterSkills     []string
	Exclude          []string
	MCPEnvs          []string
	ExtraArgs        []string
}

// DefaultPaths returns global user paths rooted at HOME (overridable via AGENTCTL_HOME).
func DefaultPaths() (Paths, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return Paths{}, fmt.Errorf("resolve home directory: %w", err)
	}
	return PathsFromHome(home, os.Getenv("AGENTCTL_HOME")), nil
}

// PathsFromHome constructs Paths for a given home directory (useful for tests).
func PathsFromHome(home, stateOverride string) Paths {
	stateDir := stateOverride
	if stateDir == "" {
		stateDir = filepath.Join(home, ".agentctl")
	}
	return Paths{
		HomeDir:              home,
		StateDir:             stateDir,
		ReposDir:             filepath.Join(stateDir, "repos"),
		BackupsDir:           filepath.Join(stateDir, "backups"),
		RegistryFile:         filepath.Join(stateDir, "registry.json"),
		AgentsSkillsDir:      filepath.Join(home, ".agents", "skills"),
		ClaudeSkillsDir:      filepath.Join(home, ".claude", "skills"),
		CodexSkillsDir:       filepath.Join(home, ".codex", "skills"),
		AgySkillsDir:         filepath.Join(home, ".gemini", "antigravity", "skills"),
		AgyCLISkillsDir:      filepath.Join(home, ".gemini", "antigravity-cli", "skills"),
		OmpSkillsDir:         filepath.Join(home, ".omp", "agent", "skills"),
		CommandCodeSkillsDir: filepath.Join(home, ".commandcode", "skills"),
		ClaudeMCPFile:        filepath.Join(home, ".claude.json"),
		CodexConfigFile:      filepath.Join(home, ".codex", "config.toml"),
		AgyMCPFile:           filepath.Join(home, ".gemini", "config", "mcp_config.json"),
		OmpMCPFile:           filepath.Join(home, ".omp", "agent", "mcp.json"),
		CommandCodeMCP:       filepath.Join(home, ".commandcode", "mcp.json"),
		AgyPluginsDir:        filepath.Join(home, ".gemini", "config", "plugins"),
	}
}

// EnsureDirs creates the required state and global skill directories.
func (p Paths) EnsureDirs() error {
	dirs := []string{
		filepath.Join(p.ReposDir, "skills"),
		filepath.Join(p.ReposDir, "plugins"),
		filepath.Join(p.ReposDir, "mcps"),
		p.AgentsSkillsDir,
		p.ClaudeSkillsDir,
	}
	for _, d := range dirs {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return fmt.Errorf("mkdir %s: %w", d, err)
		}
	}
	return nil
}

// DefaultOptions returns Options with all supported agents enabled.
func DefaultOptions() Options {
	agents := make([]string, len(AllAgents))
	copy(agents, AllAgents)
	return Options{SelectedAgents: agents}
}

// HasAgent reports whether the named agent is included in the current selection.
func (o Options) HasAgent(name string) bool {
	return slices.Contains(o.SelectedAgents, name)
}

// NormalizeType normalizes plural or singular resource types to skill/mcp/plugin.
func NormalizeType(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "skill", "skills":
		return "skill", nil
	case "mcp", "mcps":
		return "mcp", nil
	case "plugin", "plugins":
		return "plugin", nil
	case "":
		return "", nil
	default:
		return "", fmt.Errorf("unknown resource type %q (expected: skill, mcp, plugin)", raw)
	}
}

// Terminal output helpers.
var useColor = isTerminal(os.Stdout)

func isTerminal(f *os.File) bool {
	fi, err := f.Stat()
	if err != nil {
		return false
	}
	return (fi.Mode() & os.ModeCharDevice) != 0
}

func colorize(code, s string) string {
	if !useColor {
		return s
	}
	return "\033[" + code + "m" + s + "\033[0m"
}

func Info(format string, args ...any) {
	fmt.Printf("%s %s\n", colorize("34", "[info]"), fmt.Sprintf(format, args...))
}

func OK(format string, args ...any) {
	fmt.Printf("%s   %s\n", colorize("32", "[ok]"), fmt.Sprintf(format, args...))
}

func Warn(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "%s %s\n", colorize("33", "[warn]"), fmt.Sprintf(format, args...))
}

func Err(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "%s  %s\n", colorize("31", "[err]"), fmt.Sprintf(format, args...))
}

func Bold(s string) string { return colorize("1", s) }
func Dim(s string) string  { return colorize("2", s) }
func Green(s string) string {
	return colorize("32", s)
}
func Yellow(s string) string {
	return colorize("33", s)
}
