package harness

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rLukoyanov/tokenmaxing/internal/config"
)

func newTestEnv(t *testing.T) (Env, string) {
	t.Helper()
	root := t.TempDir()
	env := Env{
		Home:      filepath.Join(root, "home"),
		ConfigDir: filepath.Join(root, "config"),
		CWD:       filepath.Join(root, "work"),
	}
	for _, dir := range []string{env.Home, env.ConfigDir, env.CWD} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return env, root
}

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func readTestFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func readTop(t *testing.T, path string) map[string]json.RawMessage {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(stripJSONC(data), &top); err != nil {
		t.Fatalf("%s is not valid JSONC: %v", path, err)
	}
	return top
}

func sectionOf(t *testing.T, top map[string]json.RawMessage, key string) map[string]json.RawMessage {
	t.Helper()
	var section map[string]json.RawMessage
	if err := json.Unmarshal(top[key], &section); err != nil {
		t.Fatalf("section %q is invalid: %v", key, err)
	}
	return section
}

func TestAdoptImportsAndRewrites(t *testing.T) {
	env, root := newTestEnv(t)
	claudePath := filepath.Join(env.ConfigDir, "Claude", "claude_desktop_config.json")
	opencodePath := filepath.Join(env.CWD, "opencode.json")

	claudeSrc := `{
  "globalShortcut": "Cmd+Space",
  "mcpServers": {
    "tokenmaxing": {"command": "/old/tokenmaxing"},
    "filesystem": {"command": "/bin/echo", "args": ["-y", "fs", "/tmp"]},
    "remote": {"url": "https://example.com/mcp", "headers": {"Authorization": "Bearer token"}}
  }
}
`
	opencodeSrc := `{
  "$schema": "https://opencode.ai/config.json",
  "mcp": {
    "memory": {"type": "local", "command": ["/bin/echo", "-y", "memory"], "environment": {"LOG": "warn"}},
    "off": {"type": "local", "command": ["/bin/false"], "enabled": false}
  }
}
`
	writeTestFile(t, claudePath, claudeSrc)
	writeTestFile(t, opencodePath, opencodeSrc)
	cfgPath := filepath.Join(root, "tokenmaxing.json")

	report, err := Adopt(Options{
		Binary:     "/opt/bin/tokenmaxing",
		ConfigPath: cfgPath,
		Env:        env,
		Adapters:   []Adapter{adapters[0], adapters[2]},
	})
	if err != nil {
		t.Fatalf("Adopt() error = %v", err)
	}

	if !report.ConfigWritten {
		t.Error("ConfigWritten = false, want true")
	}
	if len(report.Added) != 3 {
		t.Fatalf("Added = %v, want 3 servers", report.Added)
	}
	added := map[string]bool{}
	for _, imp := range report.Added {
		added[imp.Name] = true
	}
	for _, name := range []string{"filesystem", "remote", "memory"} {
		if !added[name] {
			t.Errorf("server %q was not imported", name)
		}
	}
	if added["off"] {
		t.Error("disabled opencode server was imported")
	}

	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if len(cfg.Servers) != 3 {
		t.Fatalf("config servers = %d, want 3", len(cfg.Servers))
	}
	if cfg.Servers["filesystem"].Command != "/bin/echo" {
		t.Errorf("filesystem = %+v", cfg.Servers["filesystem"])
	}
	if cfg.Servers["remote"].Headers["Authorization"] != "Bearer token" {
		t.Errorf("remote = %+v", cfg.Servers["remote"])
	}
	if cfg.Servers["memory"].Env["LOG"] != "warn" {
		t.Errorf("memory = %+v", cfg.Servers["memory"])
	}
	if info, err := os.Stat(cfgPath); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("config mode = %v, want 0600", info.Mode().Perm())
	}

	claudeTop := readTop(t, claudePath)
	if _, ok := claudeTop["globalShortcut"]; !ok {
		t.Error("Claude Desktop lost an unrelated top-level key")
	}
	claudeServers := sectionOf(t, claudeTop, "mcpServers")
	if len(claudeServers) != 1 {
		t.Fatalf("Claude Desktop has %d servers, want 1: %v", len(claudeServers), claudeServers)
	}
	var claudeEntry struct {
		Command string   `json:"command"`
		Args    []string `json:"args"`
	}
	if err := json.Unmarshal(claudeServers["tokenmaxing"], &claudeEntry); err != nil {
		t.Fatal(err)
	}
	if claudeEntry.Command != "/opt/bin/tokenmaxing" ||
		strings.Join(claudeEntry.Args, " ") != "serve --config "+cfgPath {
		t.Errorf("Claude Desktop entry = %+v", claudeEntry)
	}

	opencodeTop := readTop(t, opencodePath)
	if _, ok := opencodeTop["$schema"]; !ok {
		t.Error("opencode lost $schema")
	}
	opencodeServers := sectionOf(t, opencodeTop, "mcp")
	if len(opencodeServers) != 1 {
		t.Fatalf("opencode has %d servers, want 1", len(opencodeServers))
	}
	var opencodeEntry struct {
		Type    string   `json:"type"`
		Command []string `json:"command"`
	}
	if err := json.Unmarshal(opencodeServers["tokenmaxing"], &opencodeEntry); err != nil {
		t.Fatal(err)
	}
	if opencodeEntry.Type != "local" || len(opencodeEntry.Command) != 4 {
		t.Errorf("opencode entry = %+v", opencodeEntry)
	}

	if got := readTestFile(t, claudePath+".bak"); got != claudeSrc {
		t.Errorf("Claude Desktop backup differs from the original file")
	}
	if got := readTestFile(t, opencodePath+".bak"); got != opencodeSrc {
		t.Errorf("opencode backup differs from the original file")
	}

	rewritten := 0
	for _, file := range report.Files {
		if file.Rewritten {
			rewritten++
		}
	}
	if rewritten != 2 {
		t.Errorf("rewritten files = %d, want 2", rewritten)
	}
}

func TestAdoptDryRunWritesNothing(t *testing.T) {
	env, root := newTestEnv(t)
	claudePath := filepath.Join(env.ConfigDir, "Claude", "claude_desktop_config.json")
	src := `{"mcpServers":{"fs":{"command":"/bin/echo"}}}`
	writeTestFile(t, claudePath, src)
	cfgPath := filepath.Join(root, "tokenmaxing.json")

	report, err := Adopt(Options{
		Binary:     "/opt/bin/tokenmaxing",
		ConfigPath: cfgPath,
		Env:        env,
		Adapters:   []Adapter{adapters[0]},
		Explicit:   true,
		DryRun:     true,
	})
	if err != nil {
		t.Fatalf("Adopt() error = %v", err)
	}
	if report.ConfigWritten {
		t.Error("ConfigWritten = true in dry run")
	}
	if _, err := os.Stat(cfgPath); !os.IsNotExist(err) {
		t.Error("dry run created the tokenmaxing config")
	}
	if got := readTestFile(t, claudePath); got != src {
		t.Error("dry run modified the client config")
	}
	if _, err := os.Stat(claudePath + ".bak"); !os.IsNotExist(err) {
		t.Error("dry run created a backup")
	}
	for _, file := range report.Files {
		if file.Rewritten {
			t.Error("dry run reports a rewritten file")
		}
	}
}

func TestAdoptKeepsExistingServer(t *testing.T) {
	env, root := newTestEnv(t)
	claudePath := filepath.Join(env.ConfigDir, "Claude", "claude_desktop_config.json")
	writeTestFile(t, claudePath, `{
		"mcpServers": {
			"filesystem": {"command": "/bin/echo", "args": ["desktop"]},
			"newserver": {"command": "/bin/true"}
		}
	}`)

	cfgPath := filepath.Join(root, "tokenmaxing.json")
	writeTestFile(t, cfgPath, `{
		"mcpServers": {
			"filesystem": {"command": "/bin/true", "description": "existing"}
		}
	}`)

	report, err := Adopt(Options{
		Binary:     "/opt/bin/tokenmaxing",
		ConfigPath: cfgPath,
		Env:        env,
		Adapters:   []Adapter{adapters[0]},
		Explicit:   true,
	})
	if err != nil {
		t.Fatalf("Adopt() error = %v", err)
	}

	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Servers["filesystem"].Command != "/bin/true" {
		t.Errorf("existing server was overwritten: %+v", cfg.Servers["filesystem"])
	}
	if _, ok := cfg.Servers["newserver"]; !ok {
		t.Error("new server was not imported")
	}

	found := false
	for _, conflict := range report.Conflicts {
		if conflict.Name == "filesystem" {
			found = true
		}
	}
	if !found {
		t.Errorf("Conflicts = %v, want a filesystem conflict", report.Conflicts)
	}
}

func TestAdoptExplicitHarnessRequiresConfig(t *testing.T) {
	env, root := newTestEnv(t)
	_, err := Adopt(Options{
		Binary:     "/opt/bin/tokenmaxing",
		ConfigPath: filepath.Join(root, "tokenmaxing.json"),
		Env:        env,
		Adapters:   []Adapter{adapters[0]},
		Explicit:   true,
	})
	if err == nil || !strings.Contains(err.Error(), "no Claude Desktop configuration") {
		t.Fatalf("Adopt() error = %v, want a missing-config error", err)
	}
}

func TestAdoptSkipsFileWithMalformedEntry(t *testing.T) {
	env, root := newTestEnv(t)
	claudePath := filepath.Join(env.ConfigDir, "Claude", "claude_desktop_config.json")
	src := `{"mcpServers":{"broken":{},"good":{"command":"/bin/true"}}}`
	writeTestFile(t, claudePath, src)

	report, err := Adopt(Options{
		Binary:     "/opt/bin/tokenmaxing",
		ConfigPath: filepath.Join(root, "tokenmaxing.json"),
		Env:        env,
		Adapters:   []Adapter{adapters[0]},
		Explicit:   true,
	})
	if err == nil {
		t.Fatal("Adopt() = nil error, want nothing-to-adopt")
	}
	if got := readTestFile(t, claudePath); got != src {
		t.Error("client file was rewritten despite a malformed entry")
	}
	if len(report.Files) != 1 || !report.Files[0].Skipped {
		t.Errorf("Files = %+v, want one skipped file", report.Files)
	}
	if len(report.Warnings) == 0 {
		t.Error("expected a warning about the malformed entry")
	}
}

func TestAdoptClaudeCodeBothScopes(t *testing.T) {
	env, root := newTestEnv(t)
	userPath := filepath.Join(env.Home, ".claude.json")
	projectPath := filepath.Join(env.CWD, ".mcp.json")
	writeTestFile(t, userPath, `{"mcpServers":{"user-server":{"type":"stdio","command":"/bin/echo"}},"numStartups":12,"projects":{"`+env.CWD+`":{"mcpServers":{"local":{"command":"/bin/true"}}}}}`)
	writeTestFile(t, projectPath, `{"mcpServers":{"project-server":{"type":"stdio","command":"/bin/true"}}}`)

	report, err := Adopt(Options{
		Binary:     "/opt/bin/tokenmaxing",
		ConfigPath: filepath.Join(root, "tokenmaxing.json"),
		Env:        env,
		Adapters:   []Adapter{adapters[1]},
		Explicit:   true,
	})
	if err != nil {
		t.Fatalf("Adopt() error = %v", err)
	}
	if len(report.Added) != 2 {
		t.Fatalf("Added = %v, want two servers", report.Added)
	}

	for _, path := range []string{userPath, projectPath} {
		top := readTop(t, path)
		servers := sectionOf(t, top, "mcpServers")
		if len(servers) != 1 {
			t.Fatalf("%s has %d servers, want 1", path, len(servers))
		}
		var entry struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal(servers["tokenmaxing"], &entry); err != nil {
			t.Fatal(err)
		}
		if entry.Type != "stdio" {
			t.Errorf("%s tokenmaxing entry type = %q, want stdio", path, entry.Type)
		}
	}
	if _, ok := readTop(t, userPath)["numStartups"]; !ok {
		t.Error("~/.claude.json lost unrelated state")
	}
	var projects map[string]json.RawMessage
	if err := json.Unmarshal(readTop(t, userPath)["projects"], &projects); err != nil {
		t.Fatalf("projects key is invalid: %v", err)
	}
	if _, ok := projects[env.CWD]; !ok {
		t.Error("~/.claude.json lost its projects tree")
	}
}
