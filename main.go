package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/ranggaariq/agentctl/internal/config"
	"github.com/ranggaariq/agentctl/internal/inspect"
	"github.com/ranggaariq/agentctl/internal/mcp"
	"github.com/ranggaariq/agentctl/internal/plugin"
	"github.com/ranggaariq/agentctl/internal/skill"
	"github.com/ranggaariq/agentctl/internal/syncer"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		config.Err("%v", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		printUsage()
		return nil
	}

	opts := config.DefaultOptions()
	var positional []string

	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			opts.ExtraArgs = append(opts.ExtraArgs, args[i+1:]...)
			break
		}
		switch arg {
		case "-h", "--help":
			printUsage()
			return nil
		case "-v", "--version":
			fmt.Printf("agentctl %s\n", config.Version)
			return nil
		case "--dry-run":
			opts.DryRun = true
		case "--force":
			opts.Force = true
		case "--all":
			opts.IncludeAllSkills = true
		case "--name":
			if i+1 >= len(args) {
				return fmt.Errorf("--name requires a value")
			}
			i++
			opts.CustomName = args[i]
		case "--prefer":
			if i+1 >= len(args) {
				return fmt.Errorf("--prefer requires an agent name")
			}
			i++
			opts.PreferAgent = args[i]
		case "--exclude":
			if i+1 >= len(args) {
				return fmt.Errorf("--exclude requires a comma-separated list")
			}
			i++
			for _, ex := range strings.Split(args[i], ",") {
				ex = strings.TrimSpace(ex)
				if ex != "" {
					opts.Exclude = append(opts.Exclude, ex)
				}
			}
		case "--skill":
			if i+1 >= len(args) {
				return fmt.Errorf("--skill requires a value")
			}
			i++
			opts.FilterSkills = append(opts.FilterSkills, args[i])
		case "--env":
			if i+1 >= len(args) {
				return fmt.Errorf("--env requires KEY=VALUE")
			}
			i++
			opts.MCPEnvs = append(opts.MCPEnvs, args[i])
		case "--agents":
			if i+1 >= len(args) {
				return fmt.Errorf("--agents requires a comma-separated list")
			}
			i++
			var selected []string
			for _, a := range strings.Split(args[i], ",") {
				a = strings.TrimSpace(strings.ToLower(a))
				if a != "" {
					selected = append(selected, a)
				}
			}
			opts.SelectedAgents = selected
		default:
			if strings.HasPrefix(arg, "-") {
				return fmt.Errorf("unknown option %q (use '--' to pass flags to an MCP server command)", arg)
			}
			positional = append(positional, arg)
		}
	}

	if len(positional) == 0 {
		printUsage()
		return nil
	}

	paths, err := config.DefaultPaths()
	if err != nil {
		return err
	}

	action := strings.ToLower(positional[0])
	rawType := ""
	target := ""
	if len(positional) > 1 {
		rawType = positional[1]
	}
	if len(positional) > 2 {
		target = positional[2]
	}

	return dispatch(paths, opts, action, rawType, target)
}

func dispatch(paths config.Paths, opts config.Options, action, rawType, target string) error {
	switch action {
	case "add":
		rtype, err := config.NormalizeType(rawType)
		if err != nil {
			return err
		}
		if rtype == "" {
			return fmt.Errorf("usage: agentctl add <skill|mcp|plugin> <target>")
		}
		if target == "" {
			return fmt.Errorf("usage: agentctl add %s <target>", rtype)
		}
		switch rtype {
		case "skill":
			return skill.Add(paths, opts, target)
		case "mcp":
			return mcp.Add(paths, opts, target)
		case "plugin":
			return plugin.Add(paths, opts, target)
		default:
			return fmt.Errorf("unknown resource type %q", rtype)
		}
	case "remove", "rm":
		rtype, err := config.NormalizeType(rawType)
		if err != nil {
			return err
		}
		if rtype == "" {
			return fmt.Errorf("usage: agentctl remove <skill|mcp|plugin> <target>")
		}
		if target == "" {
			return fmt.Errorf("usage: agentctl remove %s <target>", rtype)
		}
		switch rtype {
		case "skill":
			return skill.Remove(paths, opts, target)
		case "mcp":
			return mcp.Remove(paths, opts, target)
		case "plugin":
			return plugin.Remove(paths, opts, target)
		default:
			return fmt.Errorf("unknown resource type %q", rtype)
		}
	case "update", "up":
		if rawType == "" {
			if err := skill.Update(paths, opts, ""); err != nil {
				return err
			}
			if err := mcp.Update(paths, opts, ""); err != nil {
				return err
			}
			return plugin.Update(paths, opts, "")
		}
		rtype, err := config.NormalizeType(rawType)
		if err != nil {
			return err
		}
		switch rtype {
		case "skill":
			return skill.Update(paths, opts, target)
		case "mcp":
			return mcp.Update(paths, opts, target)
		case "plugin":
			return plugin.Update(paths, opts, target)
		default:
			return fmt.Errorf("unknown resource type %q", rtype)
		}
	case "sync":
		if rawType == "" {
			return syncer.SyncAll(paths, opts)
		}
		rtype, err := config.NormalizeType(rawType)
		if err != nil {
			return err
		}
		switch rtype {
		case "skill":
			_, err := syncer.SyncSkills(paths, opts)
			return err
		case "mcp":
			_, err := syncer.SyncMCPs(paths, opts)
			return err
		default:
			return fmt.Errorf("sync supports 'skill' or 'mcp' (got %q)", rtype)
		}
	case "list", "ls":
		rtype, err := config.NormalizeType(rawType)
		if err != nil {
			return err
		}
		return inspect.List(paths, rtype)
	case "status", "doctor":
		return inspect.Status(paths)
	case "help":
		printUsage()
		return nil
	default:
		return fmt.Errorf("unknown action %q (expected: add, remove, update, sync, list, status)", action)
	}
}

func printUsage() {
	fmt.Printf(`%s v%s — Global skill, plugin, and MCP manager for AI coding agents
Agents: claude, codex, agy, omp, commandcode

%s
  agentctl <action> <type> [target] [options] [-- extra-args...]
  agentctl sync [skill|mcp] [options]
  agentctl list [skill|mcp|plugin]
  agentctl update [skill|mcp|plugin] [target]
  agentctl status

%s
  add              Install a skill, mcp, or plugin globally for all agents
  remove, rm       Remove an installed skill, mcp, or plugin from all agents
  update, up       Check upstream repo(s) for updates and sync if changed
  sync             Consolidate existing skills & MCPs across agents (keeps newest)
  list, ls         List managed resources and global MCPs across agents
  status, doctor   Show detected agents, config paths, and health

%s
  skill, skills    Agent skills (cloned to ~/.agentctl/repos/skills, linked to
                   ~/.agents/skills & ~/.claude/skills)
  mcp, mcps        MCP servers (local CLI auto-discovery, URL, npm, git, or custom)
  plugin, plugins  Agent plugins (installed via each agent's plugin system)

%s
  --all                Include all SKILL.md files in repo (ignore plugin.json filter)
  --skill <name>       Install only specific skill(s) from repo (repeatable)
  --name <name>        Override resource name (useful for URL/npm MCPs)
  --prefer <agent>     Prefer a specific agent when resolving sync conflicts
  --exclude <csv>      Comma-separated skill/MCP names to skip during sync
  --env <KEY=VAL>      Add environment variable for MCP server (repeatable)
  --agents <csv>       Comma-separated subset: claude,codex,agy,omp,commandcode
  --dry-run            Show planned changes without modifying files
  --force              Overwrite existing non-agentctl symlinks or configs
  -h, --help           Show this help
  -v, --version        Show version

%s
  agentctl add skill https://github.com/mattpocock/skills
  agentctl add skill mattpocock/skills --all
  agentctl update skill
  agentctl remove skill mattpocock/skills

  agentctl add mcp figcraft
  agentctl add mcp pdfcraft
  agentctl add mcp figcraft -- --automation-read-root ~/dev
  agentctl add mcp https://mcp.clickup.com/mcp --name clickup
  agentctl add mcp @playwright/mcp@latest --name playwright
  agentctl remove mcp pdfcraft

  agentctl add plugin https://github.com/owner/plugin-repo
  agentctl update plugin
  agentctl remove plugin plugin-name

  agentctl sync --dry-run
  agentctl sync skill --exclude caveman,ponytail
  agentctl sync mcp --prefer claude
`,
		config.Bold("agentctl"), config.Version,
		config.Bold("USAGE"),
		config.Bold("ACTIONS"),
		config.Bold("TYPES"),
		config.Bold("OPTIONS"),
		config.Bold("EXAMPLES"),
	)
}
