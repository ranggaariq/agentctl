package syncer

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/ranggaariq/agentctl/internal/config"
)

func TestSyncMCPsReplicatesMissingServers(t *testing.T) {
	home := t.TempDir()
	paths := config.PathsFromHome(home, "")

	// Seed AGY with pdfcraft only
	if err := os.MkdirAll(filepath.Dir(paths.AgyMCPFile), 0o755); err != nil {
		t.Fatal(err)
	}
	agyCfg := `{"mcpServers":{"pdfcraft":{"command":"/usr/bin/pdfcraft-cli","args":["mcp"],"disabled":false}}}`
	if err := os.WriteFile(paths.AgyMCPFile, []byte(agyCfg), 0o600); err != nil {
		t.Fatal(err)
	}

	// Seed Codex TOML with node_repl (internal, should be skipped) and customsrv
	if err := os.MkdirAll(filepath.Dir(paths.CodexConfigFile), 0o755); err != nil {
		t.Fatal(err)
	}
	codexCfg := `
[mcp_servers.node_repl]
command = "/usr/lib/node_repl"

[mcp_servers.customsrv]
command = "/usr/bin/custom-cli"
args = ["mcp", "--flag"]
`
	if err := os.WriteFile(paths.CodexConfigFile, []byte(codexCfg), 0o600); err != nil {
		t.Fatal(err)
	}

	// Select JSON agents for isolated test (avoid invoking host codex binary)
	opts := config.DefaultOptions()
	opts.SelectedAgents = []string{"claude", "agy", "omp", "commandcode"}

	summary, err := SyncMCPs(paths, opts)
	if err != nil {
		t.Fatalf("SyncMCPs: %v", err)
	}
	if summary.Synced != 2 {
		t.Fatalf("Synced = %d, want 2 (pdfcraft and customsrv)", summary.Synced)
	}
	if summary.Skipped != 1 {
		t.Fatalf("Skipped = %d, want 1 (node_repl)", summary.Skipped)
	}

	// Verify both pdfcraft and customsrv exist in claude, omp, and commandcode, and node_repl does NOT.
	for _, cfgPath := range []string{paths.ClaudeMCPFile, paths.OmpMCPFile, paths.CommandCodeMCP} {
		raw, err := os.ReadFile(cfgPath)
		if err != nil {
			t.Fatalf("read %s: %v", cfgPath, err)
		}
		var doc struct {
			MCPServers map[string]map[string]any `json:"mcpServers"`
		}
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatalf("parse %s: %v", cfgPath, err)
		}
		if _, ok := doc.MCPServers["pdfcraft"]; !ok {
			t.Errorf("expected pdfcraft in %s", cfgPath)
		}
		if _, ok := doc.MCPServers["customsrv"]; !ok {
			t.Errorf("expected customsrv in %s", cfgPath)
		}
		if _, ok := doc.MCPServers["node_repl"]; ok {
			t.Errorf("internal node_repl should not be synced to %s", cfgPath)
		}
	}

	// Second run must be idempotent
	summary2, err := SyncMCPs(paths, opts)
	if err != nil {
		t.Fatalf("second SyncMCPs: %v", err)
	}
	if summary2.Synced != 0 || summary2.AlreadyOK != 2 {
		t.Errorf("second run: Synced=%d AlreadyOK=%d, want 0 and 2", summary2.Synced, summary2.AlreadyOK)
	}
}
