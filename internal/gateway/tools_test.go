package gateway

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func newTestClient(t *testing.T, gw *Gateway) *mcp.ClientSession {
	t.Helper()
	ctx := context.Background()

	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	if _, err := gw.Server().Connect(ctx, serverTransport, nil); err != nil {
		t.Fatalf("connect gateway server: %v", err)
	}

	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "0.0.1"}, nil)
	session, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatalf("connect test client: %v", err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

func structured[T any](t *testing.T, result *mcp.CallToolResult) T {
	t.Helper()
	if result.IsError {
		t.Fatalf("tool call failed: %+v", result.Content)
	}
	raw, err := json.Marshal(result.StructuredContent)
	if err != nil {
		t.Fatalf("marshal structured content: %v", err)
	}
	var out T
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal structured content: %v", err)
	}
	return out
}

func callTool(t *testing.T, session *mcp.ClientSession, name string, args map[string]any) *mcp.CallToolResult {
	t.Helper()
	result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("CallTool(%s) error = %v", name, err)
	}
	return result
}

func TestGatewaySearchServers(t *testing.T) {
	gw := New("test", fixtureRegistry(), nil)
	session := newTestClient(t, gw)

	out := structured[SearchServersOutput](t, callTool(t, session, "search_servers", map[string]any{
		"query": "filesystem",
	}))
	if len(out.Servers) != 1 || out.Servers[0].Name != "filesystem" {
		t.Fatalf("search_servers returned %+v, want only filesystem", out.Servers)
	}
	if !out.Servers[0].Connected || out.Servers[0].ToolCount != 2 {
		t.Fatalf("filesystem summary = %+v, want connected with 2 tools", out.Servers[0])
	}
}
