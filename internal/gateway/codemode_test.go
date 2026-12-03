package gateway

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/rLukoyanov/tokenmaxing/internal/codemode"
	"github.com/rLukoyanov/tokenmaxing/internal/config"
)

func TestGatewayAdvertisesCodeModeTools(t *testing.T) {
	gw := New("test", fixtureRegistry(), nil)
	session := newTestClient(t, gw)

	var names []string
	for tool, err := range session.Tools(context.Background(), nil) {
		if err != nil {
			t.Fatalf("Tools() error = %v", err)
		}
		names = append(names, tool.Name)
	}
	sort.Strings(names)

	want := []string{"execute", "get_api", "search_servers"}
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Fatalf("advertised tools = %v, want %v", names, want)
	}
}

func TestGetAPIReturnsTypesAsText(t *testing.T) {
	gw := NewWithOptions("test", fixtureRegistry(), nil, Options{})
	session := newTestClient(t, gw)

	result := callTool(t, session, "get_api", map[string]any{"servers": []any{"filesystem"}})
	text := toolResultText(t, result)
	for _, want := range []string{"declare const servers", "type R =", "read_file(input:", "write_file(input:"} {
		if !strings.Contains(text, want) {
			t.Fatalf("get_api text missing %q:\n%s", want, text)
		}
	}

	out := structured[GetAPIOutput](t, result)
	if out.Types != "" {
		t.Fatalf("get_api serialized types into structured content; it should be text only")
	}
}

func TestGetAPIFiltersTools(t *testing.T) {
	gw := NewWithOptions("test", fixtureRegistry(), nil, Options{})
	session := newTestClient(t, gw)

	text := toolResultText(t, callTool(t, session, "get_api", map[string]any{
		"servers": []any{"filesystem"},
		"tools":   []any{"read_file"},
	}))
	if !strings.Contains(text, "read_file") {
		t.Fatalf("get_api text missing read_file:\n%s", text)
	}
	if strings.Contains(text, "write_file") {
		t.Fatalf("get_api text includes a filtered-out tool:\n%s", text)
	}
}

func TestGetAPIUnknownServer(t *testing.T) {
	gw := NewWithOptions("test", fixtureRegistry(), nil, Options{})
	session := newTestClient(t, gw)

	text := toolResultText(t, callTool(t, session, "get_api", map[string]any{
		"servers": []any{"nope"},
	}))
	if !strings.Contains(text, `unknown server "nope"`) {
		t.Fatalf("get_api text = %q, want an unknown-server hint", text)
	}
}

func TestGetAPIDetail(t *testing.T) {
	longTool := "First sentence. " + strings.Repeat("more tool detail ", 30) + "TOOLTAIL"
	longProp := "Short hint. " + strings.Repeat("more property detail ", 20) + "PROPTAIL"

	registry := NewRegistry()
	registry.AddServer("server", config.TransportStdio, "Test server", true)
	registry.MarkConnected("server", []*mcp.Tool{{
		Name:        "long_tool",
		Description: longTool,
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"arg": map[string]any{"type": "string", "description": longProp},
			},
		},
	}})
	gw := New("test", registry, nil)
	session := newTestClient(t, gw)

	brief := toolResultText(t, callTool(t, session, "get_api", map[string]any{
		"servers": []string{"server"},
	}))
	if strings.Contains(brief, "TOOLTAIL") || strings.Contains(brief, "PROPTAIL") {
		t.Fatalf("brief get_api leaked long descriptions:\n%s", brief)
	}

	full := toolResultText(t, callTool(t, session, "get_api", map[string]any{
		"servers": []string{"server"},
		"detail":  "full",
	}))
	for _, want := range []string{"TOOLTAIL", "PROPTAIL"} {
		if !strings.Contains(full, want) {
			t.Fatalf("full get_api missing %q:\n%s", want, full)
		}
	}

	bad := callTool(t, session, "get_api", map[string]any{
		"servers": []string{"server"},
		"detail":  "verbose",
	})
	if !bad.IsError {
		t.Fatal("get_api accepted an unknown detail value")
	}
}

func TestGetAPICapsOutput(t *testing.T) {
	registry := NewRegistry()
	registry.AddServer("filesystem", config.TransportStdio, "Local files", true)
	registry.MarkConnected("filesystem", []*mcp.Tool{{
		Name:        "huge",
		Description: strings.Repeat("x", maxAPIBytes),
	}})
	gw := NewWithOptions("test", registry, nil, Options{})
	session := newTestClient(t, gw)

	result := callTool(t, session, "get_api", map[string]any{
		"servers": []any{"filesystem"},
		"detail":  "full",
	})
	if !result.IsError {
		t.Fatal("get_api did not reject an oversized API")
	}
	if !strings.Contains(toolResultText(t, result), "limit") {
		t.Fatalf("get_api text = %q, want a size-limit message", toolResultText(t, result))
	}
}

func TestGetAPIConnectsOnDemand(t *testing.T) {
	registry := fixtureRegistry()
	registry.AddServer("lazy", config.TransportStdio, "Lazily loaded server", false)
	provider := &recordingProvider{
		caller: &recordingCaller{},
		onEnsure: func(name string) {
			registry.MarkConnected(name, []*mcp.Tool{{Name: "lazy_tool", Description: "Loaded on demand"}})
		},
	}
	gw := NewWithOptions("test", registry, provider, Options{})
	session := newTestClient(t, gw)

	text := toolResultText(t, callTool(t, session, "get_api", map[string]any{
		"servers": []any{"lazy"},
	}))
	if got := provider.ensuredServers(); len(got) != 1 || got[0] != "lazy" {
		t.Fatalf("Ensure() calls = %v, want [lazy]", got)
	}
	if !strings.Contains(text, "lazy_tool") {
		t.Fatalf("get_api text missing lazy_tool:\n%s", text)
	}
}

func TestExecuteRunsSandboxAndReturnsLogs(t *testing.T) {
	path := fakeDeno(t, `
emit '{"type":"log","text":"hello from sandbox"}'
emit '{"type":"done","ok":true}'
`)
	gw := NewWithOptions("test", fixtureRegistry(), &recordingProvider{caller: &recordingCaller{}}, Options{
		DenoPath: path,
	})
	session := newTestClient(t, gw)

	result := callTool(t, session, "execute", map[string]any{"code": "console.log('hello from sandbox')"})
	if result.IsError {
		t.Fatalf("execute returned an error: %s", toolResultText(t, result))
	}
	if got := toolResultText(t, result); got != "hello from sandbox" {
		t.Fatalf("execute text = %q, want hello from sandbox", got)
	}
}

func TestExecuteReportsScriptError(t *testing.T) {
	path := fakeDeno(t, `
emit '{"type":"log","text":"partial"}'
emit '{"type":"done","ok":false,"error":"boom"}'
`)
	gw := NewWithOptions("test", fixtureRegistry(), &recordingProvider{caller: &recordingCaller{}}, Options{
		DenoPath: path,
	})
	session := newTestClient(t, gw)

	result := callTool(t, session, "execute", map[string]any{"code": "throw new Error('boom')"})
	if !result.IsError {
		t.Fatal("execute did not report the script error")
	}
	text := toolResultText(t, result)
	if !strings.Contains(text, "partial") || !strings.Contains(text, "boom") {
		t.Fatalf("execute text = %q, want partial output and the error", text)
	}
}

func TestExecuteTimesOut(t *testing.T) {
	path := fakeDeno(t, `exec sleep 5`)
	gw := NewWithOptions("test", fixtureRegistry(), &recordingProvider{caller: &recordingCaller{}}, Options{
		DenoPath: path,
	})
	session := newTestClient(t, gw)

	started := time.Now()
	result := callTool(t, session, "execute", map[string]any{"code": "while(true){}", "timeoutMs": 200})
	if !result.IsError {
		t.Fatal("execute did not report the timeout")
	}
	if !strings.Contains(toolResultText(t, result), "timed out") {
		t.Fatalf("execute text = %q, want a timeout message", toolResultText(t, result))
	}
	if elapsed := time.Since(started); elapsed > 3*time.Second {
		t.Fatalf("execute took %s, want it to stop near the deadline", elapsed)
	}
}

func TestExecuteRejectsForbiddenCode(t *testing.T) {
	gw := NewWithOptions("test", fixtureRegistry(), &recordingProvider{caller: &recordingCaller{}}, Options{
		DenoPath: fakeDeno(t, ""),
	})
	session := newTestClient(t, gw)

	result := callTool(t, session, "execute", map[string]any{"code": `const x = await import("/etc/passwd");`})
	if !result.IsError {
		t.Fatal("execute did not reject a forbidden import")
	}
	if !strings.Contains(toolResultText(t, result), "not allowed") {
		t.Fatalf("execute text = %q, want a not-allowed message", toolResultText(t, result))
	}
}

func TestExecutePassesAllowedHosts(t *testing.T) {
	path := fakeDeno(t, `
case "$*" in
  *--allow-net=api.example.com:443*) emit '{"type":"log","text":"allowlist-ok"}' ;;
  *) emit '{"type":"log","text":"allowlist-missing"}' ;;
esac
emit '{"type":"done","ok":true}'
`)
	gw := NewWithOptions("test", fixtureRegistry(), &recordingProvider{caller: &recordingCaller{}}, Options{
		DenoPath:     path,
		AllowedHosts: []string{"api.example.com:443"},
	})
	session := newTestClient(t, gw)

	result := callTool(t, session, "execute", map[string]any{"code": "console.log('x')"})
	if got := toolResultText(t, result); got != "allowlist-ok" {
		t.Fatalf("execute text = %q, want the configured allowlist passed to Deno", got)
	}
}

func TestExecuteBridgesUpstreamCalls(t *testing.T) {
	path := fakeDeno(t, `
emit '{"type":"call","id":1,"server":"filesystem","tool":"read_file","arguments":{"path":"/tmp/a"}}'
IFS= read -r line
case "$line" in
  *'"ok":true'*) emit '{"type":"log","text":"bridged"}' ;;
  *) emit '{"type":"log","text":"bridge-failed"}' ;;
esac
emit '{"type":"done","ok":true}'
`)
	caller := &recordingCaller{}
	provider := &recordingProvider{caller: caller}
	gw := NewWithOptions("test", fixtureRegistry(), provider, Options{
		DenoPath: path,
	})
	session := newTestClient(t, gw)

	result := callTool(t, session, "execute", map[string]any{
		"code": `const r = await servers["filesystem"]["read_file"]({path:"/tmp/a"}); console.log(r.text)`,
	})
	if got := toolResultText(t, result); got != "bridged" {
		t.Fatalf("execute text = %q, want bridged", got)
	}
	if got := provider.ensuredServers(); len(got) != 1 || got[0] != "filesystem" {
		t.Fatalf("Ensure() calls = %v, want [filesystem]", got)
	}
	tool, args := caller.lastCall()
	if tool != "read_file" || args["path"] != "/tmp/a" {
		t.Fatalf("upstream call = %q %+v, want read_file path=/tmp/a", tool, args)
	}
}

func TestExecuteOverStdioAndDeno(t *testing.T) {
	if _, err := codemode.LookPath(""); err != nil {
		t.Skip("deno is not installed")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	upstreams := NewUpstreams("test", map[string]config.Server{
		"helper": {
			Command: os.Args[0],
			Args:    []string{"-test.run=TestUpstreamHelperServer"},
			Env:     map[string]string{"TOKENMAXING_TEST_UPSTREAM": "1"},
		},
	})
	t.Cleanup(func() { _ = upstreams.Close() })

	if got := upstreams.ConnectAuto(ctx); got != 1 {
		t.Fatalf("ConnectAuto() connected %d servers, want 1", got)
	}

	gw := NewWithOptions("test", upstreams.Registry(), upstreams, Options{})
	session := newTestClient(t, gw)

	api := toolResultText(t, callTool(t, session, "get_api", map[string]any{
		"servers": []any{"helper"},
	}))
	if !strings.Contains(api, "echo") {
		t.Fatalf("get_api text missing echo:\n%s", api)
	}

	result := callTool(t, session, "execute", map[string]any{
		"code": `const r = await servers["helper"]["echo"]({ text: "hi" }); console.log(r.text);`,
	})
	if result.IsError {
		t.Fatalf("execute failed: %s", toolResultText(t, result))
	}
	if got := toolResultText(t, result); got != "echo:hi" {
		t.Fatalf("execute text = %q, want echo:hi", got)
	}
}

// fakeDeno writes an executable shell script speaking the sandbox protocol.
func fakeDeno(t *testing.T, body string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fake deno uses a POSIX shell script")
	}
	path := filepath.Join(t.TempDir(), "deno")
	prelude := "#!/bin/sh\nemit() { printf '%s%s\\n' '__TOKENMAXING__ ' \"$1\"; }\n"
	if err := os.WriteFile(path, []byte(prelude+body+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

type recordingProvider struct {
	mu       sync.Mutex
	ensured  []string
	caller   ToolCaller
	err      error
	onEnsure func(name string)
}

func (p *recordingProvider) Ensure(_ context.Context, name string) (ToolCaller, error) {
	p.mu.Lock()
	p.ensured = append(p.ensured, name)
	p.mu.Unlock()
	if p.onEnsure != nil {
		p.onEnsure(name)
	}
	if p.err != nil {
		return nil, p.err
	}
	return p.caller, nil
}

func (p *recordingProvider) ensuredServers() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]string, len(p.ensured))
	copy(out, p.ensured)
	return out
}

type recordingCaller struct {
	mu     sync.Mutex
	tool   string
	args   map[string]any
	result *mcp.CallToolResult
	err    error
}

func (c *recordingCaller) CallTool(_ context.Context, name string, arguments map[string]any) (*mcp.CallToolResult, error) {
	c.mu.Lock()
	c.tool = name
	c.args = arguments
	c.mu.Unlock()
	if c.err != nil {
		return nil, c.err
	}
	if c.result != nil {
		return c.result, nil
	}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "upstream"}}}, nil
}

func (c *recordingCaller) lastCall() (string, map[string]any) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.tool, c.args
}
