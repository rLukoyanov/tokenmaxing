package codemode

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// fakeDeno writes an executable shell script that speaks the sandbox protocol.
// The runner's flags and file paths are ignored by the script.
func fakeDeno(t *testing.T, script string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fake deno uses a POSIX shell script")
	}
	path := filepath.Join(t.TempDir(), "deno")
	prelude := "#!/bin/sh\nemit() { printf '%s%s\\n' '__TOKENMAXING__ ' \"$1\"; }\n"
	if err := os.WriteFile(path, []byte(prelude+script+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

type bridgeCall struct {
	server string
	tool   string
	args   map[string]any
}

type fakeBridge struct {
	mu     sync.Mutex
	calls  []bridgeCall
	result *mcp.CallToolResult
	err    error
}

func (b *fakeBridge) Call(_ context.Context, server, tool string, args map[string]any) (*mcp.CallToolResult, error) {
	b.mu.Lock()
	b.calls = append(b.calls, bridgeCall{server: server, tool: tool, args: args})
	b.mu.Unlock()
	if b.err != nil {
		return nil, b.err
	}
	if b.result != nil {
		return b.result, nil
	}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "upstream-ok"}}}, nil
}

func (b *fakeBridge) recorded() []bridgeCall {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]bridgeCall, len(b.calls))
	copy(out, b.calls)
	return out
}

func TestRunnerCapturesConsoleOutput(t *testing.T) {
	path := fakeDeno(t, `
emit '{"type":"log","text":"hello"}'
emit '{"type":"log","text":"world"}'
emit '{"type":"done","ok":true}'
`)
	runner := &Runner{DenoPath: path}
	output, err := runner.Run(context.Background(), "// noop", nil, nil)
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if got, want := output.Text, "hello\nworld"; got != want {
		t.Fatalf("Run() text = %q, want %q", got, want)
	}
	if output.Error != "" || output.TimedOut {
		t.Fatalf("Run() = %+v, want a clean result", output)
	}
}

func TestRunnerBridgesCalls(t *testing.T) {
	path := fakeDeno(t, `
emit '{"type":"call","id":1,"server":"fs","tool":"read","arguments":{"path":"/tmp/a"}}'
IFS= read -r line
case "$line" in
  *'"ok":true'*) emit '{"type":"log","text":"result-ok"}' ;;
  *) emit '{"type":"log","text":"result-missing"}' ;;
esac
emit '{"type":"done","ok":true}'
`)
	bridge := &fakeBridge{}
	runner := &Runner{DenoPath: path}
	output, err := runner.Run(context.Background(), "// noop", nil, bridge)
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if !strings.Contains(output.Text, "result-ok") {
		t.Fatalf("Run() text = %q, want the child to see an ok result", output.Text)
	}
	calls := bridge.recorded()
	if len(calls) != 1 || calls[0].server != "fs" || calls[0].tool != "read" {
		t.Fatalf("bridge calls = %+v, want one fs/read call", calls)
	}
	if calls[0].args["path"] != "/tmp/a" {
		t.Fatalf("bridge args = %+v, want path=/tmp/a", calls[0].args)
	}
}

func TestRunnerReportsBridgeError(t *testing.T) {
	path := fakeDeno(t, `
emit '{"type":"call","id":1,"server":"fs","tool":"read"}'
IFS= read -r line
case "$line" in
  *'"ok":false'*) emit '{"type":"log","text":"got-error"}' ;;
  *) emit '{"type":"log","text":"got-result"}' ;;
esac
emit '{"type":"done","ok":true}'
`)
	bridge := &fakeBridge{err: errors.New("connection refused")}
	runner := &Runner{DenoPath: path}
	output, err := runner.Run(context.Background(), "// noop", nil, bridge)
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if !strings.Contains(output.Text, "got-error") {
		t.Fatalf("Run() text = %q, want the child to see an error result", output.Text)
	}
}

func TestRunnerRejectsNonObjectArguments(t *testing.T) {
	path := fakeDeno(t, `
emit '{"type":"call","id":1,"server":"fs","tool":"read","arguments":"nope"}'
IFS= read -r line
case "$line" in
  *'"ok":false'*) emit '{"type":"log","text":"bad-args"}' ;;
  *) emit '{"type":"log","text":"accepted"}' ;;
esac
emit '{"type":"done","ok":true}'
`)
	bridge := &fakeBridge{}
	runner := &Runner{DenoPath: path}
	output, err := runner.Run(context.Background(), "// noop", nil, bridge)
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if !strings.Contains(output.Text, "bad-args") {
		t.Fatalf("Run() text = %q, want the child to see an argument error", output.Text)
	}
	if calls := bridge.recorded(); len(calls) != 0 {
		t.Fatalf("bridge calls = %+v, want none for invalid arguments", calls)
	}
}

func TestRunnerReportsScriptError(t *testing.T) {
	path := fakeDeno(t, `
emit '{"type":"log","text":"before"}'
emit '{"type":"done","ok":false,"error":"boom","stack":"at user.ts:1"}'
`)
	runner := &Runner{DenoPath: path}
	output, err := runner.Run(context.Background(), "// noop", nil, nil)
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if output.Text != "before" {
		t.Fatalf("Run() text = %q, want before", output.Text)
	}
	if !strings.Contains(output.Error, "boom") || !strings.Contains(output.Error, "user.ts:1") {
		t.Fatalf("Run() error = %q, want boom and its stack", output.Error)
	}
}

func TestRunnerIgnoresNonProtocolOutput(t *testing.T) {
	path := fakeDeno(t, `
printf '%s\n' 'this is not json'
emit '{"type":"unknown"}'
emit '{"type":"log","text":"kept"}'
emit '{"type":"done","ok":true}'
`)
	runner := &Runner{DenoPath: path}
	output, err := runner.Run(context.Background(), "// noop", nil, nil)
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if output.Text != "kept" {
		t.Fatalf("Run() text = %q, want kept", output.Text)
	}
}

func TestRunnerTimesOut(t *testing.T) {
	path := fakeDeno(t, `exec sleep 5`)
	runner := &Runner{DenoPath: path}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()

	started := time.Now()
	output, err := runner.Run(ctx, "// noop", nil, nil)
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if !output.TimedOut {
		t.Fatalf("Run() = %+v, want TimedOut", output)
	}
	if elapsed := time.Since(started); elapsed > 3*time.Second {
		t.Fatalf("Run() took %s, want it to stop near the deadline", elapsed)
	}
}

func TestRunnerTruncatesOutput(t *testing.T) {
	path := fakeDeno(t, `
i=0
while [ "$i" -lt 300 ]; do
  emit '{"type":"log","text":"0123456789"}'
  i=$((i+1))
done
emit '{"type":"done","ok":true}'
`)
	runner := &Runner{DenoPath: path, MaxOutputBytes: 64}
	output, err := runner.Run(context.Background(), "// noop", nil, nil)
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if !strings.Contains(output.Text, "[output truncated]") {
		t.Fatalf("Run() text was not truncated: %q", output.Text)
	}
	if len(output.Text) > 200 {
		t.Fatalf("Run() text = %d bytes, want it near the 64-byte limit", len(output.Text))
	}
}

func TestRunnerRejectsOversizedCode(t *testing.T) {
	runner := &Runner{DenoPath: "/does/not/matter", MaxCodeBytes: 8}
	if _, err := runner.Run(context.Background(), "0123456789", nil, nil); err == nil {
		t.Fatal("Run() = nil, want an error for oversized code")
	}
}

func TestRunnerReportsMissingDeno(t *testing.T) {
	runner := &Runner{DenoPath: filepath.Join(t.TempDir(), "missing-deno")}
	_, err := runner.Run(context.Background(), "// noop", nil, nil)
	if !errors.Is(err, ErrDenoNotFound) {
		t.Fatalf("Run() error = %v, want ErrDenoNotFound", err)
	}
}

func TestSandboxArgsDenyAllPermissions(t *testing.T) {
	args := sandboxArgs("main.ts", nil)
	for _, want := range []string{
		"--deny-net",
		"--deny-read",
		"--deny-write",
		"--deny-env",
		"--deny-run",
		"--deny-sys",
		"--deny-ffi",
	} {
		if !slices.Contains(args, want) {
			t.Fatalf("sandboxArgs() missing %q: %v", want, args)
		}
	}
	for _, forbidden := range []string{
		"--allow-net",
		"--allow-read",
		"--allow-write",
		"--allow-env",
		"--allow-run",
		"--allow-ffi",
		"--allow-all",
		"-A",
	} {
		if slices.Contains(args, forbidden) {
			t.Fatalf("sandboxArgs() contains %q: %v", forbidden, args)
		}
	}
}

func TestSandboxArgsAllowsConfiguredHosts(t *testing.T) {
	args := sandboxArgs("main.ts", []string{"api.example.com:443", "localhost:3001", "api.example.com:443"})
	joined := strings.Join(args, " ")
	if !strings.Contains(joined, "--allow-net=api.example.com:443,localhost:3001") {
		t.Fatalf("sandboxArgs() missing scoped allow-net: %v", args)
	}
	if slices.Contains(args, "--deny-net") {
		t.Fatalf("sandboxArgs() has --deny-net with an allowlist: %v", args)
	}
	for _, forbidden := range []string{"--allow-net", "-A", "--allow-all"} {
		if slices.Contains(args, forbidden) {
			t.Fatalf("sandboxArgs() contains unrestricted %q: %v", forbidden, args)
		}
	}
}

// Real Deno integration tests. They are skipped when deno is not installed.

func realDeno(t *testing.T) string {
	t.Helper()
	path, err := LookPath("")
	if err != nil {
		t.Skip("deno is not installed")
	}
	return path
}

func TestRealDenoTSTypesAndConsole(t *testing.T) {
	code := `
const answer: number = 42;
const label: string = "answer";
console.log(label, answer);
`
	runner := &Runner{DenoPath: realDeno(t)}
	output, err := runner.Run(context.Background(), code, map[string][]string{}, nil)
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if output.Error != "" {
		t.Fatalf("Run() script error = %s", output.Error)
	}
	if output.Text != "answer 42" {
		t.Fatalf("Run() text = %q, want %q", output.Text, "answer 42")
	}
}

func TestRealDenoChainsCalls(t *testing.T) {
	code := `
const first = await servers["math"]["double"]({ value: 2 }) as any;
const second = await servers["math"]["double"]({ value: Number(first.text) }) as any;
console.log(second.text);
`
	bridge := &fakeBridge{
		result: &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "4"}}},
	}
	runner := &Runner{DenoPath: realDeno(t)}
	output, err := runner.Run(context.Background(), code, map[string][]string{"math": {"double"}}, bridge)
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if output.Error != "" {
		t.Fatalf("Run() script error = %s", output.Error)
	}
	if output.Text != "4" {
		t.Fatalf("Run() text = %q, want 4", output.Text)
	}
	calls := bridge.recorded()
	if len(calls) != 2 {
		t.Fatalf("bridge calls = %d, want 2", len(calls))
	}
	if calls[1].args["value"] != float64(4) {
		t.Fatalf("second call args = %+v, want value=4 from the first result", calls[1].args)
	}
}

func TestRealDenoRunsCallsInParallel(t *testing.T) {
	code := `
const [a, b] = await Promise.all([
  servers["math"]["double"]({ value: 1 }),
  servers["math"]["double"]({ value: 2 }),
]) as any[];
console.log(a.text, b.text);
`
	bridge := &fakeBridge{
		result: &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "ok"}}},
	}
	runner := &Runner{DenoPath: realDeno(t)}
	output, err := runner.Run(context.Background(), code, map[string][]string{"math": {"double"}}, bridge)
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if output.Error != "" {
		t.Fatalf("Run() script error = %s", output.Error)
	}
	if output.Text != "ok ok" {
		t.Fatalf("Run() text = %q, want %q", output.Text, "ok ok")
	}
	if calls := bridge.recorded(); len(calls) != 2 {
		t.Fatalf("bridge calls = %d, want 2", len(calls))
	}
}

func TestRealDenoHidesHostApis(t *testing.T) {
	code := `
console.log(typeof (globalThis as any).Deno);
console.log(typeof (globalThis as any).servers);
`
	runner := &Runner{DenoPath: realDeno(t)}
	output, err := runner.Run(context.Background(), code, map[string][]string{}, nil)
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if output.Error != "" {
		t.Fatalf("Run() script error = %s", output.Error)
	}
	if output.Text != "undefined\nobject" {
		t.Fatalf("Run() text = %q, want Deno hidden and servers visible", output.Text)
	}
}

func TestRealDenoDisablesDynamicCode(t *testing.T) {
	code := `
try {
  eval("1 + 1");
  console.log("eval-allowed");
} catch {
  console.log("eval-blocked");
}
try {
  new Function("return 1")();
  console.log("function-allowed");
} catch {
  console.log("function-blocked");
}
`
	runner := &Runner{DenoPath: realDeno(t)}
	output, err := runner.Run(context.Background(), code, map[string][]string{}, nil)
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if output.Error != "" {
		t.Fatalf("Run() script error = %s", output.Error)
	}
	if output.Text != "eval-blocked\nfunction-blocked" {
		t.Fatalf("Run() text = %q, want dynamic code disabled", output.Text)
	}
}

func TestRealDenoBlocksLocalNetwork(t *testing.T) {
	var hit atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hit.Store(true)
		_, _ = w.Write([]byte("ok"))
	}))
	defer server.Close()

	code := fmt.Sprintf(`
try {
  const response = await fetch(%q);
  console.log("allowed", response.status);
} catch {
  console.log("blocked");
}`, server.URL)
	runner := &Runner{DenoPath: realDeno(t)}
	output, err := runner.Run(context.Background(), code, map[string][]string{}, nil)
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if output.Error != "" {
		t.Fatalf("Run() script error = %s", output.Error)
	}
	if output.Text != "blocked" {
		t.Fatalf("Run() text = %q, want the local request blocked", output.Text)
	}
	if hit.Load() {
		t.Fatal("sandbox reached a local HTTP server")
	}
}

func TestRealDenoAllowsConfiguredHostOnly(t *testing.T) {
	var allowedHit, deniedHit atomic.Bool
	allowed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		allowedHit.Store(true)
		_, _ = w.Write([]byte("ok"))
	}))
	defer allowed.Close()
	denied := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		deniedHit.Store(true)
		_, _ = w.Write([]byte("should not be reached"))
	}))
	defer denied.Close()

	allowedHost := strings.TrimPrefix(allowed.URL, "http://")
	code := fmt.Sprintf(`
try {
  const response = await fetch(%q);
  console.log("allowed:" + await response.text());
} catch {
  console.log("allowed-blocked");
}
try {
  await fetch(%q);
  console.log("denied-allowed");
} catch {
  console.log("denied-blocked");
}`, allowed.URL, denied.URL)

	runner := &Runner{DenoPath: realDeno(t), AllowedHosts: []string{allowedHost}}
	output, err := runner.Run(context.Background(), code, map[string][]string{}, nil)
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if output.Error != "" {
		t.Fatalf("Run() script error = %s", output.Error)
	}
	if output.Text != "allowed:ok\ndenied-blocked" {
		t.Fatalf("Run() text = %q, want only the configured host reachable", output.Text)
	}
	if !allowedHit.Load() {
		t.Fatal("the configured host was not reached")
	}
	if deniedHit.Load() {
		t.Fatal("the sandbox reached a host outside the allowlist")
	}
}

func TestRealDenoBlocksNetwork(t *testing.T) {
	code := `
try {
  await fetch("https://example.com");
  console.log("allowed");
} catch {
  console.log("blocked");
}
`
	runner := &Runner{DenoPath: realDeno(t)}
	output, err := runner.Run(context.Background(), code, map[string][]string{}, nil)
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if output.Error != "" {
		t.Fatalf("Run() script error = %s", output.Error)
	}
	if output.Text != "blocked" {
		t.Fatalf("Run() text = %q, want network access blocked", output.Text)
	}
}
