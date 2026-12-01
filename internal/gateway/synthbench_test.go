package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/rLukoyanov/tokenmaxing/internal/config"
)

// TestSyntheticScalingBenchmark measures the proxy against a generated MCP
// server with 50, 70 and 150 tools. It shows how definition size, get_api
// size, flow tokens and latency scale with the catalog.
//
//	TOKENMAXING_REAL_BENCH=1 go test ./internal/gateway -run TestSyntheticScalingBenchmark -v
func TestSyntheticScalingBenchmark(t *testing.T) {
	if os.Getenv("TOKENMAXING_REAL_BENCH") != "1" {
		t.Skip("set TOKENMAXING_REAL_BENCH=1 to run the scaling benchmark")
	}
	if _, err := exec.LookPath("deno"); err != nil {
		t.Skip("deno is not installed")
	}

	enc := tokenEncoder(t)
	t.Logf("%-6s %12s %12s %12s %12s %12s %10s %10s %10s",
		"tools", "defs direct", "defs code", "get_api", "flow direct", "flow code", "saved", "direct_ms", "code_ms")

	for _, count := range []int{50, 70, 150} {
		t.Run(fmt.Sprintf("tools_%d", count), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()

			server := config.Server{
				Command: os.Args[0],
				Args:    []string{"-test.run=TestSyntheticMCPServer"},
				Env: map[string]string{
					"TOKENMAXING_SYNTH_SERVER": "1",
					"TOKENMAXING_SYNTH_TOOLS":  strconv.Itoa(count),
				},
				Description: fmt.Sprintf("Synthetic catalog with %d tools", count),
			}

			upstreams := NewUpstreams("bench", map[string]config.Server{"synth": server})
			t.Cleanup(func() { _ = upstreams.Close() })
			if connected := upstreams.ConnectAuto(ctx); connected != 1 {
				t.Fatalf("ConnectAuto() connected %d servers, want 1", connected)
			}

			tools, ok := upstreams.Registry().Tools("synth")
			if !ok || len(tools) != count {
				t.Fatalf("Tools(synth) = %d tools, %v; want %d", len(tools), ok, count)
			}

			directDefs := realToolsJSON(t, tools)
			directDefsTokens := countTokens(enc, directDefs)

			gw := New("bench", upstreams.Registry(), upstreams)
			session := newTestClient(t, gw)
			gatewayDefs := renderToolDefs(t, gatewayToolDefs(t, session))
			gatewayDefsTokens := countTokens(enc, gatewayDefs)

			apiText := realGetAPI(t, session, "synth")
			apiTokens := countTokens(enc, apiText)
			if len(apiText) > maxAPIBytes {
				t.Fatalf("get_api returned %d bytes, limit is %d", len(apiText), maxAPIBytes)
			}

			names := []string{tools[0].Name, tools[len(tools)/2].Name, tools[len(tools)-1].Name}
			namesJSON, err := json.Marshal(names)
			if err != nil {
				t.Fatal(err)
			}
			request := "Call three synthetic tools and report their outputs."

			caller, err := upstreams.Ensure(ctx, "synth")
			if err != nil {
				t.Fatalf("Ensure(synth): %v", err)
			}
			var (
				directTurns   []string
				directOutputs []string
			)
			directStart := time.Now()
			for _, name := range names {
				result, err := caller.CallTool(ctx, name, map[string]any{"query": "bench"})
				if err != nil {
					t.Fatalf("call %s: %v", name, err)
				}
				text := toolResultText(t, result)
				directOutputs = append(directOutputs, text)
				directTurns = append(directTurns, realToolCall(name, map[string]any{"query": "bench"})+"\n"+text)
			}
			directMS := time.Since(directStart).Milliseconds()

			script := fmt.Sprintf(`const names = %s;
const out = await Promise.all(names.map((name) => servers.synth[name]({ query: "bench" })));
console.log(out.map((r) => r.text).join("\n"));`, namesJSON)

			var (
				codeOutput string
				codeTimes  []int64
			)
			for i := 0; i < 3; i++ {
				start := time.Now()
				result := callTool(t, session, "execute", map[string]any{"code": script, "timeoutMs": 60000})
				if i == 0 {
					codeOutput = toolResultText(t, result)
				}
				codeTimes = append(codeTimes, time.Since(start).Milliseconds())
			}
			codeMS := medianInt64(codeTimes)

			for _, want := range directOutputs {
				if !strings.Contains(codeOutput, want) {
					t.Fatalf("code-mode output missing %q:\n%s", want, codeOutput)
				}
			}

			directFlow := realFlowTokens(enc, directDefs, request, directTurns...)
			codeFlow := realFlowTokens(enc, gatewayDefs, request,
				realToolCall("get_api", map[string]any{"servers": []string{"synth"}}),
				apiText,
				realExecuteCall(t, script),
				codeOutput,
			)
			if gatewayDefsTokens >= directDefsTokens {
				t.Fatalf("code-mode definitions %d >= direct %d", gatewayDefsTokens, directDefsTokens)
			}
			if codeFlow >= directFlow {
				t.Fatalf("code-mode flow %d >= direct flow %d", codeFlow, directFlow)
			}

			saved := 100 * (1 - float64(codeFlow)/float64(directFlow))
			t.Logf("%-6d %12d %12d %12d %12d %12d %9.1f%% %10d %10d",
				count, directDefsTokens, gatewayDefsTokens, apiTokens, directFlow, codeFlow, saved, directMS, codeMS)
		})
	}
}
