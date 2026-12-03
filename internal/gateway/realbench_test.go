package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	tiktoken "github.com/pkoukk/tiktoken-go"
	"github.com/rLukoyanov/tokenmaxing/internal/config"
)

// TestRealServerBenchmark exercises tokenmaxing against real MCP servers:
// filesystem, memory, everything, and (when available) GitHub. It measures
// tool-definition tokens, model-flow tokens, wall-clock latency, and output
// correctness.
//
// It is opt-in because it downloads npm packages, needs Deno, and may call the
// GitHub API:
//
//	TOKENMAXING_REAL_BENCH=1 go test ./internal/gateway -run TestRealServerBenchmark -v
func TestRealServerBenchmark(t *testing.T) {
	if os.Getenv("TOKENMAXING_REAL_BENCH") != "1" {
		t.Skip("set TOKENMAXING_REAL_BENCH=1 to run the real-server benchmark")
	}
	for _, tool := range []string{"npx", "deno"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not installed", tool)
		}
	}

	enc := tokenEncoder(t)
	dir := t.TempDir()
	files := map[string]string{
		"alpha.md": "# Alpha\n\nline one\nline two\n",
		"beta.md":  "beta\n\ngamma delta\n",
		"gamma.md": "one\ntwo\nthree\n\nfour\n",
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()

	// Warm the npx cache so the 20-second MCP handshake does not race a package
	// download on a cold machine.
	for _, pkg := range []string{
		"@modelcontextprotocol/server-filesystem",
		"@modelcontextprotocol/server-memory",
		"@modelcontextprotocol/server-everything",
	} {
		warmNPM(t, pkg)
	}

	servers := map[string]config.Server{
		"filesystem": {
			Command:     "npx",
			Args:        []string{"-y", "@modelcontextprotocol/server-filesystem", dir},
			Description: "Read and write files in the benchmark workspace",
		},
		"memory": {
			Command:     "npx",
			Args:        []string{"-y", "@modelcontextprotocol/server-memory"},
			Env:         map[string]string{"MEMORY_FILE_PATH": filepath.Join(dir, "memory.jsonl")},
			Description: "Knowledge graph memory",
		},
		"everything": {
			Command:     "npx",
			Args:        []string{"-y", "@modelcontextprotocol/server-everything"},
			Description: "Reference MCP server with example tools",
		},
	}
	if wrapper, ok := githubWrapper(); ok {
		servers["github"] = config.Server{
			Command:     wrapper,
			Args:        []string{"--toolsets", "default", "--read-only"},
			Description: "GitHub repositories, issues and pull requests",
		}
	}

	upstreams := NewUpstreams("bench", servers)
	t.Cleanup(func() { _ = upstreams.Close() })
	if connected := upstreams.ConnectAuto(ctx); connected == 0 {
		t.Fatal("no upstream server connected")
	}

	gw := New("bench", upstreams.Registry(), upstreams)
	session := newTestClient(t, gw)

	// Definitions.
	directDefsText := realDirectDefs(t, upstreams.Registry())
	gatewayDefsText := renderToolDefs(t, gatewayToolDefs(t, session))
	directDefsTokens := countTokens(enc, directDefsText)
	gatewayDefsTokens := countTokens(enc, gatewayDefsText)

	t.Logf("definitions: direct=%d tokens, code mode=%d tokens, saved=%.1f%%",
		directDefsTokens, gatewayDefsTokens,
		100*(1-float64(gatewayDefsTokens)/float64(directDefsTokens)))

	t.Logf("%-12s %6s %12s %12s", "server", "tools", "defs tokens", "get_api tokens")
	var totalTools int
	for _, name := range upstreams.Registry().ConnectedServerNames() {
		tools, _ := upstreams.Registry().Tools(name)
		totalTools += len(tools)
		apiText := realGetAPI(t, session, name)
		t.Logf("%-12s %6d %12d %12d",
			name, len(tools), countTokens(enc, realToolsJSON(t, tools)), countTokens(enc, apiText))
	}
	t.Logf("connected servers=%d tools=%d", len(upstreams.Registry().ConnectedServerNames()), totalTools)

	// Task 1: read three files and report line counts.
	const runs = 3
	fsRequest := "Read the three markdown files in the workspace and report each file's non-empty line count."
	fsNames := []string{"alpha.md", "beta.md", "gamma.md"}

	var (
		directRead      map[string]string
		directReadTurns []string
		directReadTimes []int64
	)
	for i := 0; i < runs; i++ {
		results, turns, ms := realFilesystemDirect(t, ctx, upstreams, dir, fsNames)
		if i == 0 {
			directRead, directReadTurns = results, turns
		}
		directReadTimes = append(directReadTimes, ms)
	}
	directReadMS := medianInt64(directReadTimes)

	var (
		codeRead      string
		codeReadText  string
		codeReadTimes []int64
	)
	for i := 0; i < runs; i++ {
		script, text, ms := realFilesystemCode(t, ctx, session, dir, fsNames)
		if i == 0 {
			codeRead, codeReadText = script, text
		}
		codeReadTimes = append(codeReadTimes, ms)
	}
	codeReadMS := medianInt64(codeReadTimes)

	wantLines := make(map[string]int, len(files))
	for name, content := range files {
		wantLines[name] = nonEmptyLines(content)
	}
	for name, lines := range wantLines {
		want := fmt.Sprintf("%s: %d lines", name, lines)
		if !strings.Contains(codeReadText, want) {
			t.Fatalf("code-mode output missing %q:\n%s", want, codeReadText)
		}
	}
	for name := range directRead {
		if !strings.Contains(codeReadText, name) {
			t.Fatalf("code-mode output missing file %q:\n%s", name, codeReadText)
		}
	}

	directReadFlow := realFlowTokens(enc, directDefsText, fsRequest, directReadTurns...)
	codeReadFlow := realFlowTokens(enc, gatewayDefsText, fsRequest,
		realToolCall("get_api", map[string]any{"servers": []string{"filesystem"}}),
		realGetAPI(t, session, "filesystem"),
		realExecuteCall(t, codeRead),
		codeReadText,
	)

	t.Logf("task=filesystem-read3 calls_direct=%d calls_code=1 direct_flow=%d code_flow=%d saved=%.1f%% direct_ms=%d code_ms=%d",
		len(directReadTurns), directReadFlow, codeReadFlow,
		100*(1-float64(codeReadFlow)/float64(directReadFlow)), directReadMS, codeReadMS)

	// Task 2: GitHub report for the top three Go MCP repositories.
	if _, ok := upstreams.Registry().Server("github"); ok {
		if tools, _ := upstreams.Registry().Tools("github"); len(tools) > 0 {
			ghRequest := "Find the top three Go repositories for MCP and report stars, latest release and latest commit."

			var (
				directGH      []string
				directGHTurns []string
				directGHTimes []int64
			)
			for i := 0; i < runs; i++ {
				names, turns, ms := realGitHubDirect(t, ctx, upstreams)
				if i == 0 {
					directGH, directGHTurns = names, turns
				}
				directGHTimes = append(directGHTimes, ms)
			}
			directGHMS := medianInt64(directGHTimes)

			var (
				codeGH      string
				codeGHText  string
				codeGHTimes []int64
			)
			for i := 0; i < runs; i++ {
				script, text, ms := realGitHubCode(t, session)
				if i == 0 {
					codeGH, codeGHText = script, text
				}
				codeGHTimes = append(codeGHTimes, ms)
			}
			codeGHMS := medianInt64(codeGHTimes)
			if len(directGH) == 0 {
				t.Fatal("GitHub returned no repositories")
			}
			matched := false
			for _, name := range directGH {
				if strings.Contains(codeGHText, name) {
					matched = true
					break
				}
			}
			if !matched {
				t.Fatalf("code-mode output matched none of %v:\n%s", directGH, codeGHText)
			}

			directGHFlow := realFlowTokens(enc, directDefsText, ghRequest, directGHTurns...)
			codeGHFlow := realFlowTokens(enc, gatewayDefsText, ghRequest,
				realToolCall("get_api", map[string]any{"servers": []string{"github"}}),
				realGetAPI(t, session, "github"),
				realExecuteCall(t, codeGH),
				codeGHText,
			)
			t.Logf("task=github-report3 calls_direct=%d calls_code=1 direct_flow=%d code_flow=%d saved=%.1f%% direct_ms=%d code_ms=%d",
				len(directGHTurns), directGHFlow, codeGHFlow,
				100*(1-float64(codeGHFlow)/float64(directGHFlow)), directGHMS, codeGHMS)
		}
	} else {
		t.Logf("github not connected; skipping GitHub task")
	}
}

// warmNPM downloads a package into the npx cache by starting it with closed
// stdin. MCP servers exit when stdin reaches EOF.
func warmNPM(t *testing.T, pkg string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "npx", "-y", pkg)
	cmd.Stdin = strings.NewReader("")
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	_ = cmd.Run()
}

func githubWrapper() (string, bool) {
	if path := os.Getenv("TOKENMAXING_GITHUB_MCP"); path != "" {
		if _, err := os.Stat(path); err == nil {
			return path, true
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", false
	}
	path := filepath.Join(home, ".local", "bin", "tokenmaxing-github-mcp")
	if _, err := os.Stat(path); err != nil {
		return "", false
	}
	cmd := exec.Command("gh", "auth", "status")
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	if err := cmd.Run(); err != nil {
		return "", false
	}
	return path, true
}

func realDirectDefs(t *testing.T, registry *Registry) string {
	t.Helper()
	var parts []string
	for _, name := range registry.ConnectedServerNames() {
		tools, _ := registry.Tools(name)
		parts = append(parts, realToolsJSON(t, tools))
	}
	return strings.Join(parts, "\n")
}

func realToolsJSON(t *testing.T, tools []*mcp.Tool) string {
	t.Helper()
	raw, err := json.Marshal(tools)
	if err != nil {
		t.Fatalf("marshal tools: %v", err)
	}
	return string(raw)
}

func realGetAPI(t *testing.T, session *mcp.ClientSession, server string) string {
	t.Helper()
	return toolResultText(t, callTool(t, session, "get_api", map[string]any{
		"servers": []string{server},
	}))
}

func realToolCall(name string, args map[string]any) string {
	raw, _ := json.Marshal(args)
	return fmt.Sprintf(`{"name":%q,"arguments":%s}`, name, raw)
}

func realExecuteCall(t *testing.T, code string) string {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"code": code})
	if err != nil {
		t.Fatalf("marshal execute call: %v", err)
	}
	return fmt.Sprintf(`{"name":"execute","arguments":%s}`, raw)
}

func realFlowTokens(enc *tiktoken.Tiktoken, defs, request string, steps ...string) int {
	history := defs + "\n" + request
	total := countTokens(enc, history)
	for _, step := range steps {
		history += "\n" + step
		total += countTokens(enc, history)
	}
	return total
}

func realFilesystemDirect(t *testing.T, ctx context.Context, upstreams *Upstreams, dir string, names []string) (map[string]string, []string, int64) {
	t.Helper()
	caller, err := upstreams.Ensure(ctx, "filesystem")
	if err != nil {
		t.Fatalf("ensure filesystem: %v", err)
	}
	start := time.Now()
	results := make(map[string]string, len(names))
	var turns []string
	for _, name := range names {
		result, err := caller.CallTool(ctx, "read_text_file", map[string]any{"path": filepath.Join(dir, name)})
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		text := toolResultText(t, result)
		results[name] = text
		turns = append(turns, realToolCall("read_text_file", map[string]any{"path": filepath.Join(dir, name)})+"\n"+text)
	}
	return results, turns, time.Since(start).Milliseconds()
}

func realFilesystemCode(t *testing.T, ctx context.Context, session *mcp.ClientSession, dir string, names []string) (string, string, int64) {
	t.Helper()
	quoted := make([]string, len(names))
	for i, name := range names {
		quoted[i] = fmt.Sprintf("%q", name)
	}
	script := fmt.Sprintf(`const dir = %q;
const files = [%s];
const out = await Promise.all(files.map(async (name) => {
  const r = await servers.filesystem.read_text_file({ path: dir + "/" + name });
  const lines = r.text.split("\n").filter((line) => line.trim().length > 0).length;
  return name + ": " + lines + " lines";
}));
console.log(out.join("\n"));`, dir, strings.Join(quoted, ", "))

	start := time.Now()
	result := callTool(t, session, "execute", map[string]any{"code": script, "timeoutMs": 60000})
	return script, toolResultText(t, result), time.Since(start).Milliseconds()
}

func realGitHubDirect(t *testing.T, ctx context.Context, upstreams *Upstreams) ([]string, []string, int64) {
	t.Helper()
	caller, err := upstreams.Ensure(ctx, "github")
	if err != nil {
		t.Fatalf("ensure github: %v", err)
	}
	start := time.Now()
	var turns []string

	search, err := caller.CallTool(ctx, "search_repositories", map[string]any{
		"query": "model context protocol language:go", "perPage": 5, "minimal_output": true,
	})
	if err != nil {
		t.Fatalf("search_repositories: %v", err)
	}
	searchText := toolResultText(t, search)
	turns = append(turns, realToolCall("search_repositories", map[string]any{
		"query": "model context protocol language:go", "perPage": 5, "minimal_output": true,
	})+"\n"+searchText)

	var parsed struct {
		Items []struct {
			FullName string `json:"full_name"`
		} `json:"items"`
	}
	if err := json.Unmarshal([]byte(searchText), &parsed); err != nil {
		t.Fatalf("parse search_repositories: %v\n%s", err, searchText)
	}
	if len(parsed.Items) == 0 {
		return nil, turns, time.Since(start).Milliseconds()
	}

	names := make([]string, 0, 3)
	for _, item := range parsed.Items {
		if len(names) == 3 {
			break
		}
		names = append(names, item.FullName)
		owner, repo, _ := strings.Cut(item.FullName, "/")

		release, err := caller.CallTool(ctx, "get_latest_release", map[string]any{"owner": owner, "repo": repo})
		if err != nil {
			t.Fatalf("get_latest_release %s: %v", item.FullName, err)
		}
		turns = append(turns, realToolCall("get_latest_release", map[string]any{"owner": owner, "repo": repo})+"\n"+toolResultText(t, release))

		commits, err := caller.CallTool(ctx, "list_commits", map[string]any{"owner": owner, "repo": repo, "perPage": 1, "fields": []string{"sha"}})
		if err != nil {
			t.Fatalf("list_commits %s: %v", item.FullName, err)
		}
		turns = append(turns, realToolCall("list_commits", map[string]any{"owner": owner, "repo": repo, "perPage": 1, "fields": []string{"sha"}})+"\n"+toolResultText(t, commits))
	}
	return names, turns, time.Since(start).Milliseconds()
}

func realGitHubCode(t *testing.T, session *mcp.ClientSession) (string, string, int64) {
	t.Helper()
	script := `const search = await servers.github.search_repositories({
  query: "model context protocol language:go",
  perPage: 5,
  minimal_output: true,
});
const repos = JSON.parse(search.text).items.slice(0, 3);
const rows = await Promise.all(repos.map(async (repo) => {
  const [owner, name] = repo.full_name.split("/");
  const [release, commits] = await Promise.all([
    servers.github.get_latest_release({ owner, repo: name }),
    servers.github.list_commits({ owner, repo: name, perPage: 1, fields: ["sha"] }),
  ]);
  let tag = "no release";
  try { tag = JSON.parse(release.text).tag_name ?? "unnamed"; } catch {}
  let sha = "";
  try { sha = JSON.parse(commits.text)[0]?.sha?.slice(0, 7) ?? ""; } catch {}
  return repo.full_name + " | stars " + repo.stargazers_count + " | " + tag + " | " + sha;
}));
console.log(rows.join("\n"));`

	start := time.Now()
	result := callTool(t, session, "execute", map[string]any{"code": script, "timeoutMs": 60000})
	return script, toolResultText(t, result), time.Since(start).Milliseconds()
}

func medianInt64(values []int64) int64 {
	if len(values) == 0 {
		return 0
	}
	sorted := make([]int64, len(values))
	copy(sorted, values)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	return sorted[len(sorted)/2]
}

func nonEmptyLines(s string) int {
	count := 0
	for _, line := range strings.Split(s, "\n") {
		if strings.TrimSpace(line) != "" {
			count++
		}
	}
	return count
}
