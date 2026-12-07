package harness

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestDecodeMCPServers(t *testing.T) {
	server, include, err := adapters[0].Decode([]byte(`{
		"command": "npx",
		"args": ["-y", "server-filesystem", "/tmp"],
		"env": {"LOG_LEVEL": "warn"},
		"description": "Files"
	}`))
	if err != nil {
		t.Fatalf("Decode() error = %v", err)
	}
	if !include {
		t.Fatal("Decode() include = false, want true")
	}
	if server.Command != "npx" || len(server.Args) != 3 || server.Env["LOG_LEVEL"] != "warn" {
		t.Fatalf("Decode() = %+v", server)
	}

	remote, include, err := adapters[0].Decode([]byte(`{"url":"https://example.com/mcp","headers":{"Authorization":"Bearer x"}}`))
	if err != nil || !include {
		t.Fatalf("Decode(remote) = %+v, %v, %v", remote, include, err)
	}
	if remote.URL != "https://example.com/mcp" || remote.Headers["Authorization"] != "Bearer x" {
		t.Fatalf("Decode(remote) = %+v", remote)
	}

	// Windsurf names the remote endpoint "serverUrl".
	windsurf, include, err := adapters[4].Decode([]byte(`{"serverUrl":"https://windsurf.example.com/mcp"}`))
	if err != nil || !include {
		t.Fatalf("Decode(serverUrl) = %+v, %v, %v", windsurf, include, err)
	}
	if windsurf.URL != "https://windsurf.example.com/mcp" {
		t.Fatalf("Decode(serverUrl) = %+v", windsurf)
	}
}

func TestDecodeMCPServersRejectsInvalid(t *testing.T) {
	cases := []string{
		`{"args":["x"]}`,
		`{"command":"x","url":"https://example.com"}`,
		`{"url":"ftp://example.com"}`,
		`{"env":{"PORT":3000},"command":"x"}`,
	}
	for _, raw := range cases {
		if _, _, err := adapters[0].Decode([]byte(raw)); err == nil {
			t.Errorf("Decode(%s) = nil error, want error", raw)
		}
	}
}

func TestDecodeOpencode(t *testing.T) {
	local, include, err := adapters[2].Decode([]byte(`{
		"type": "local",
		"command": ["npx", "-y", "server-memory"],
		"environment": {"LOG": "warn"}
	}`))
	if err != nil || !include {
		t.Fatalf("Decode(local) = %+v, %v, %v", local, include, err)
	}
	if local.Command != "npx" || len(local.Args) != 2 || local.Env["LOG"] != "warn" {
		t.Fatalf("Decode(local) = %+v", local)
	}

	remote, include, err := adapters[2].Decode([]byte(`{
		"type": "remote",
		"url": "https://example.com/mcp",
		"headers": {"X-Key": "k"}
	}`))
	if err != nil || !include {
		t.Fatalf("Decode(remote) = %+v, %v, %v", remote, include, err)
	}
	if remote.URL != "https://example.com/mcp" || remote.Headers["X-Key"] != "k" {
		t.Fatalf("Decode(remote) = %+v", remote)
	}

	_, include, err = adapters[2].Decode([]byte(`{"type":"local","command":["x"],"enabled":false}`))
	if err != nil || include {
		t.Fatalf("Decode(disabled) = include %v, err %v; want false, nil", include, err)
	}
}

func TestEncode(t *testing.T) {
	raw, err := adapters[0].Encode("/opt/tokenmaxing", "/cfg.json")
	if err != nil {
		t.Fatal(err)
	}
	var claude struct {
		Command string   `json:"command"`
		Args    []string `json:"args"`
	}
	if err := json.Unmarshal(raw, &claude); err != nil {
		t.Fatal(err)
	}
	if claude.Command != "/opt/tokenmaxing" || strings.Join(claude.Args, " ") != "serve --config /cfg.json" {
		t.Fatalf("claude entry = %+v", claude)
	}

	raw, err = adapters[2].Encode("/opt/tokenmaxing", "/cfg.json")
	if err != nil {
		t.Fatal(err)
	}
	var opencode struct {
		Type    string   `json:"type"`
		Command []string `json:"command"`
		Enabled bool     `json:"enabled"`
	}
	if err := json.Unmarshal(raw, &opencode); err != nil {
		t.Fatal(err)
	}
	if opencode.Type != "local" || !opencode.Enabled || len(opencode.Command) != 4 {
		t.Fatalf("opencode entry = %+v", opencode)
	}
}

func TestLookup(t *testing.T) {
	for _, name := range Names() {
		if _, ok := Lookup(name); !ok {
			t.Errorf("Lookup(%q) = false", name)
		}
	}
	if _, ok := Lookup("nope"); ok {
		t.Error("Lookup(nope) = true, want false")
	}
	if adapter, ok := Lookup("claude"); !ok || adapter.Name() != "claude-desktop" {
		t.Errorf("Lookup(claude) = %v, %v", adapter, ok)
	}
}
