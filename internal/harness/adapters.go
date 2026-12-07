// Package harness migrates MCP servers from other clients into tokenmaxing.
//
// Each supported client is described by an Adapter: where its configuration
// files live, which top-level key holds MCP servers, and how to encode a
// tokenmaxing entry in that client's format. Adopt reads those files, copies
// their servers into the tokenmaxing configuration, and rewrites only the MCP
// section of each client file.
package harness

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/rLukoyanov/tokenmaxing/internal/config"
)

// Env holds the directories used to locate harness configuration files.
type Env struct {
	// Home is the user's home directory.
	Home string
	// ConfigDir is the user configuration directory (os.UserConfigDir).
	ConfigDir string
	// CWD is the current working directory for project-scoped files.
	CWD string
}

// CurrentEnv builds an Env from the running process.
func CurrentEnv(cwd string) (Env, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return Env{}, err
	}
	configDir, err := os.UserConfigDir()
	if err != nil {
		return Env{}, err
	}
	return Env{Home: home, ConfigDir: configDir, CWD: cwd}, nil
}

// Adapter describes one MCP client.
type Adapter interface {
	// Name is the stable identifier used on the command line.
	Name() string
	// Title is the human-readable client name.
	Title() string
	// Section is the top-level JSON key that holds MCP servers.
	Section() string
	// Paths returns candidate configuration files, in priority order.
	Paths(env Env) []string
	// Decode converts one client server entry. The boolean is false for
	// entries that are intentionally disabled.
	Decode(raw json.RawMessage) (config.Server, bool, error)
	// Encode builds the tokenmaxing entry for this client's format.
	Encode(binary, configPath string) (json.RawMessage, error)
}

var adapters = []Adapter{
	mcpServersAdapter{
		name:  "claude-desktop",
		title: "Claude Desktop",
		paths: func(env Env) []string {
			return []string{filepath.Join(env.ConfigDir, "Claude", "claude_desktop_config.json")}
		},
	},
	mcpServersAdapter{
		name:  "claude-code",
		title: "Claude Code",
		paths: func(env Env) []string {
			paths := []string{filepath.Join(env.Home, ".claude.json")}
			if env.CWD != "" {
				paths = append(paths, filepath.Join(env.CWD, ".mcp.json"))
			}
			return paths
		},
		withType: true,
	},
	opencodeAdapter{},
	mcpServersAdapter{
		name:  "cursor",
		title: "Cursor",
		paths: func(env Env) []string {
			paths := []string{filepath.Join(env.Home, ".cursor", "mcp.json")}
			if env.CWD != "" {
				paths = append(paths, filepath.Join(env.CWD, ".cursor", "mcp.json"))
			}
			return paths
		},
	},
	mcpServersAdapter{
		name:  "windsurf",
		title: "Windsurf",
		paths: func(env Env) []string {
			return []string{filepath.Join(env.Home, ".codeium", "windsurf", "mcp_config.json")}
		},
	},
}

// All returns every supported adapter in a deterministic order.
func All() []Adapter {
	return append([]Adapter(nil), adapters...)
}

// Names returns the canonical adapter names.
func Names() []string {
	names := make([]string, 0, len(adapters))
	for _, a := range adapters {
		names = append(names, a.Name())
	}
	return names
}

// Lookup resolves an adapter by name or alias.
func Lookup(name string) (Adapter, bool) {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "claude-desktop", "claude", "desktop":
		// "claude" is ambiguous; prefer Claude Desktop, whose configuration
		// file is the one users usually mean by a plain Claude config.
		return adapters[0], true
	case "claude-code", "code":
		return adapters[1], true
	case "opencode":
		return adapters[2], true
	case "cursor":
		return adapters[3], true
	case "windsurf":
		return adapters[4], true
	}
	return nil, false
}

// mcpServersAdapter handles clients whose servers live under a top-level
// "mcpServers" object with command/args/env/url/headers fields.
type mcpServersAdapter struct {
	name     string
	title    string
	paths    func(Env) []string
	withType bool
}

func (a mcpServersAdapter) Name() string    { return a.name }
func (a mcpServersAdapter) Title() string   { return a.title }
func (a mcpServersAdapter) Section() string { return "mcpServers" }

func (a mcpServersAdapter) Paths(env Env) []string {
	return dedupe(a.paths(env))
}

func (a mcpServersAdapter) Decode(raw json.RawMessage) (config.Server, bool, error) {
	return decodeMCPServers(raw)
}

func (a mcpServersAdapter) Encode(binary, configPath string) (json.RawMessage, error) {
	entry := struct {
		Type    string   `json:"type,omitempty"`
		Command string   `json:"command"`
		Args    []string `json:"args"`
	}{
		Command: binary,
		Args:    []string{"serve", "--config", configPath},
	}
	if a.withType {
		entry.Type = "stdio"
	}
	return marshalCompact(entry)
}

type mcpServerEntry struct {
	Command     string            `json:"command"`
	Args        []string          `json:"args"`
	Env         map[string]string `json:"env"`
	URL         string            `json:"url"`
	ServerURL   string            `json:"serverUrl"`
	Headers     map[string]string `json:"headers"`
	Description string            `json:"description"`
	Type        string            `json:"type"`
	AutoConnect *bool             `json:"autoConnect"`
}

func decodeMCPServers(raw json.RawMessage) (config.Server, bool, error) {
	var entry mcpServerEntry
	if err := json.Unmarshal(raw, &entry); err != nil {
		return config.Server{}, false, err
	}
	endpoint := entry.URL
	if strings.TrimSpace(endpoint) == "" {
		// Windsurf calls the remote endpoint "serverUrl".
		endpoint = entry.ServerURL
	}
	server := config.Server{
		Command:     entry.Command,
		Args:        entry.Args,
		Env:         entry.Env,
		URL:         endpoint,
		Headers:     entry.Headers,
		Description: entry.Description,
		AutoConnect: entry.AutoConnect,
	}
	if strings.TrimSpace(server.Command) == "" && strings.TrimSpace(server.URL) == "" {
		return config.Server{}, false, errors.New(`no "command" or "url"`)
	}
	if err := server.Validate(); err != nil {
		return config.Server{}, false, err
	}
	return server, true, nil
}

// opencodeAdapter handles opencode's "mcp" section, where local servers use a
// command array and "environment" instead of "env".
type opencodeAdapter struct{}

func (opencodeAdapter) Name() string    { return "opencode" }
func (opencodeAdapter) Title() string   { return "opencode" }
func (opencodeAdapter) Section() string { return "mcp" }

func (opencodeAdapter) Paths(env Env) []string {
	var paths []string
	if env.CWD != "" {
		paths = append(paths,
			filepath.Join(env.CWD, "opencode.json"),
			filepath.Join(env.CWD, "opencode.jsonc"),
			filepath.Join(env.CWD, ".opencode", "opencode.json"),
			filepath.Join(env.CWD, ".opencode", "opencode.jsonc"),
		)
	}
	if env.Home != "" {
		paths = append(paths,
			filepath.Join(env.Home, ".config", "opencode", "opencode.json"),
			filepath.Join(env.Home, ".config", "opencode", "opencode.jsonc"),
		)
	}
	if env.ConfigDir != "" && env.ConfigDir != filepath.Join(env.Home, ".config") {
		paths = append(paths,
			filepath.Join(env.ConfigDir, "opencode", "opencode.json"),
			filepath.Join(env.ConfigDir, "opencode", "opencode.jsonc"),
		)
	}
	return dedupe(paths)
}

func (opencodeAdapter) Decode(raw json.RawMessage) (config.Server, bool, error) {
	var entry struct {
		Type        string            `json:"type"`
		Command     []string          `json:"command"`
		Environment map[string]string `json:"environment"`
		URL         string            `json:"url"`
		Headers     map[string]string `json:"headers"`
		Description string            `json:"description"`
		Enabled     *bool             `json:"enabled"`
		AutoConnect *bool             `json:"autoConnect"`
	}
	if err := json.Unmarshal(raw, &entry); err != nil {
		return config.Server{}, false, err
	}
	if entry.Enabled != nil && !*entry.Enabled {
		return config.Server{}, false, nil
	}

	server := config.Server{
		Env:         entry.Environment,
		URL:         entry.URL,
		Headers:     entry.Headers,
		Description: entry.Description,
		AutoConnect: entry.AutoConnect,
	}
	if len(entry.Command) > 0 {
		server.Command = entry.Command[0]
		server.Args = entry.Command[1:]
	}
	if strings.TrimSpace(server.Command) == "" && strings.TrimSpace(server.URL) == "" {
		return config.Server{}, false, errors.New(`no "command" or "url"`)
	}
	if err := server.Validate(); err != nil {
		return config.Server{}, false, err
	}
	return server, true, nil
}

func (opencodeAdapter) Encode(binary, configPath string) (json.RawMessage, error) {
	entry := struct {
		Type    string   `json:"type"`
		Command []string `json:"command"`
		Enabled bool     `json:"enabled"`
	}{
		Type:    "local",
		Command: []string{binary, "serve", "--config", configPath},
		Enabled: true,
	}
	return marshalCompact(entry)
}

func dedupe(paths []string) []string {
	seen := make(map[string]bool, len(paths))
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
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

func marshalCompact(v any) (json.RawMessage, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return json.RawMessage(bytes.TrimRight(buf.Bytes(), "\n")), nil
}
