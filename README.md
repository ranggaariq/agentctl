# agentctl

Lightweight, zero-dependency Go CLI to install, update, and remove **skills**, **MCP servers**, and **plugins** globally across AI coding agents in one command.

## Supported Agents

| Agent | Global Skills Path | Global MCP Config | Plugins |
|---|---|---|---|
| **Claude Code** | `~/.claude/skills/` | `~/.claude.json` | `claude plugin` |
| **Codex** | `~/.agents/skills/` | `~/.codex/config.toml` | `codex plugin` |
| **AGY (Antigravity)** | `~/.agents/skills/` | `~/.gemini/config/mcp_config.json` | `~/.gemini/config/plugins/` |
| **OMP (Oh-My-Pi)** | `~/.agents/skills/` | `~/.omp/agent/mcp.json` | `omp plugin` |
| **CommandCode** | `~/.agents/skills/` | `~/.commandcode/mcp.json` | `command-code plugins` |

## Installation

### Via `go install`

```bash
go install github.com/ranggaariq/agentctl@latest
```

### From source

```bash
git clone https://github.com/ranggaariq/agentctl.git
cd agentctl
./install.sh
```

This builds a single static binary into `~/.local/bin/agentctl`.

## Usage

### Skills

```bash
# Install skills from a GitHub repo globally for all 5 agents
agentctl add skill https://github.com/mattpocock/skills

# Install every SKILL.md in a repo (ignoring plugin.json filters)
agentctl add skill mattpocock/skills --all

# Install only specific skills from a repo
agentctl add skill mattpocock/skills --skill tdd --skill grill-me

# Check upstream repos for updates and re-sync symlinks
agentctl update skill

# Remove a skill repo and clean up its symlinks
agentctl remove skill mattpocock/skills
```

### MCP Servers

```bash
# Auto-discover a local app/CLI exposing MCP (e.g. figcraft-cli mcp)
agentctl add mcp figcraft
agentctl add mcp pdfcraft

# Pass extra flags to the MCP server command
agentctl add mcp figcraft -- --automation-read-root ~/dev

# Register a remote HTTP MCP server
agentctl add mcp https://mcp.clickup.com/mcp --name clickup

# Register an npm MCP package
agentctl add mcp @playwright/mcp@latest --name playwright

# Register a custom command directly
agentctl add mcp myserver -- /path/to/binary --flag

# Remove an MCP server from all agents
agentctl remove mcp pdfcraft
```

### Plugins

```bash
agentctl add plugin https://github.com/owner/plugin-repo
agentctl update plugin
agentctl remove plugin plugin-name
```

### Inspection & Maintenance

```bash
agentctl list                  # Show managed skills, plugins, and all global MCPs
agentctl list mcp              # Show only MCP coverage across agents
agentctl status                # Check detected agent binaries and config paths
agentctl update                # Update all tracked skills, MCPs, and plugins
```

### Global Flags

- `--all` — Include all `SKILL.md` directories in a skill repository (ignore `.claude-plugin/plugin.json` filtering)
- `--skill <name>` — Select specific skill(s) from a repository (repeatable)
- `--name <alias>` — Override resource name
- `--env KEY=VAL` — Pass environment variables to an MCP server (repeatable)
- `--agents <csv>` — Limit operations to a subset of agents (`claude,codex,agy,omp,commandcode`)
- `--dry-run` — Preview changes without writing files
- `--force` — Overwrite existing non-managed symlinks or configs

## How It Works

### Skill Discovery & Sync
1. Clones or pulls the repository into `~/.agentctl/repos/skills/<owner>--<repo>`.
2. If `.claude-plugin/plugin.json` declares a `skills` array (and neither `--all` nor `--skill` is specified), uses that list; otherwise recursively scans for `SKILL.md` directories.
3. Creates symlinks in `~/.agents/skills/<name>` (natively read by Codex, AGY, OMP, and CommandCode) and `~/.claude/skills/<name>` (read by Claude Code).
4. Tracks commit hashes and installed skill names in `~/.agentctl/registry.json`. On `update`, pulls upstream changes, links newly added skills, and removes stale symlinks for deleted skills.

### Local MCP Auto-Discovery
When given a bare name such as `figcraft`, `agentctl` resolves the executable in order:
1. Explicit command passed after `--`
2. Remote HTTP/HTTPS URL (`npx -y mcp-remote <url>`, native HTTP for CommandCode)
3. npm package (`@scope/pkg` or `npm:<pkg>`)
4. `<name>-cli` in `$PATH` / standard bin dirs supporting an `mcp` subcommand (e.g. `/usr/bin/figcraft-cli mcp`)
5. `<name>-mcp` or `mcp-<name>` standalone MCP binary (e.g. `graphify-mcp`)
6. `<name>` binary supporting an `mcp` subcommand (e.g. `cua-driver mcp`)
7. Existing entry in any configured agent's MCP file (for syncing across agents)

All JSON config updates use atomic temp-file writes and preserve existing keys and file permissions.

## Development

```bash
go test ./...
go build .
```

## License

[MIT](LICENSE)
