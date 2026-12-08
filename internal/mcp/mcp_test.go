package mcp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/ranggaariq/agentctl/internal/config"
)

func TestResolveURLNpmAndLocalCLI(t *testing.T) {
	home := t.TempDir()
	binDir := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Fake local CLI supporting `mcp` subcommand
	fakeCLI := filepath.Join(binDir, "demoapp-cli")
	script := "#!/usr/bin/env bash\necho 'Commands: mcp  Serve MCP on stdio'\n"
	if err := os.WriteFile(fakeCLI, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	paths := config.PathsFromHome(home, "")
	opts := config.DefaultOptions()

	// 1. Local CLI auto-discovery
	spec, err := Resolve(paths, opts, "demoapp")
	if err != nil {
		t.Fatalf("Resolve local CLI: %v", err)
	}
	if spec.Command != fakeCLI || len(spec.Args) != 1 || spec.Args[0] != "mcp" {
		t.Errorf("unexpected local CLI spec: %+v", spec)
	}

	// 2. Remote HTTP URL
	httpSpec, err := Resolve(paths, opts, "https://mcp.clickup.com/mcp")
	if err != nil {
		t.Fatalf("Resolve HTTP URL: %v", err)
	}
	if httpSpec.Name != "clickup" || httpSpec.Mode != "http" || httpSpec.Command != "npx" {
		t.Errorf("unexpected HTTP spec: %+v", httpSpec)
	}

	// 3. npm package
	npmSpec, err := Resolve(paths, opts, "@playwright/mcp@latest")
	if err != nil {
		t.Fatalf("Resolve npm package: %v", err)
	}
	if npmSpec.Name != "playwright" || npmSpec.Command != "npx" {
		t.Errorf("unexpected npm spec: %+v", npmSpec)
	}
}

func TestWriteAndRemoveJSONAgents(t *testing.T) {
	home := t.TempDir()
	paths := config.PathsFromHome(home, "")

	// Seed Claude config with unrelated keys to verify they are preserved.
	seed := `{"userID":"abc","mcpServers":{"existing":{"type":"stdio","command":"foo","args":[]}}}`
	if err := os.WriteFile(paths.ClaudeMCPFile, []byte(seed), 0o600); err != nil {
		t.Fatal(err)
	}

	spec := Spec{
		Name:    "figcraft",
		Mode:    "stdio",
		Command: "/usr/bin/figcraft-cli",
		Args:    []string{"mcp"},
	}

	for _, pair := range []struct{ agent, file string }{
		{"claude", paths.ClaudeMCPFile},
		{"agy", paths.AgyMCPFile},
		{"omp", paths.OmpMCPFile},
		{"commandcode", paths.CommandCodeMCP},
	} {
		if err := writeJSONAgent(pair.agent, pair.file, spec, nil, false); err != nil {
			t.Fatalf("writeJSONAgent(%s): %v", pair.agent, err)
		}
		if _, ok := readJSONServer(pair.file, "figcraft"); !ok {
			t.Errorf("%s: expected figcraft in %s", pair.agent, pair.file)
		}
	}

	// Verify unrelated key preserved in ~/.claude.json
	raw, _ := os.ReadFile(paths.ClaudeMCPFile)
	var claudeDoc map[string]any
	_ = json.Unmarshal(raw, &claudeDoc)
	if claudeDoc["userID"] != "abc" {
		t.Errorf("expected userID preserved in claude.json, got %v", claudeDoc["userID"])
	}

	if err := removeJSONAgent("claude", paths.ClaudeMCPFile, "figcraft", false); err != nil {
		t.Fatalf("removeJSONAgent: %v", err)
	}
	if _, ok := readJSONServer(paths.ClaudeMCPFile, "figcraft"); ok {
		t.Errorf("expected figcraft removed from claude.json")
	}
	if _, ok := readJSONServer(paths.ClaudeMCPFile, "existing"); !ok {
		t.Errorf("expected existing server preserved in claude.json")
	}
}
