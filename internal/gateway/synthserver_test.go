package gateway

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// TestSyntheticMCPServer is the child-process helper used by the scaling
// benchmark. It exposes TOKENMAXING_SYNTH_TOOLS tools over stdio.
func TestSyntheticMCPServer(t *testing.T) {
	if os.Getenv("TOKENMAXING_SYNTH_SERVER") != "1" {
		t.Skip("helper process only")
	}
	count, err := strconv.Atoi(os.Getenv("TOKENMAXING_SYNTH_TOOLS"))
	if err != nil || count <= 0 {
		fmt.Fprintln(os.Stderr, "TOKENMAXING_SYNTH_TOOLS must be a positive integer")
		os.Exit(2)
	}

	server := mcp.NewServer(&mcp.Implementation{Name: "synthetic", Version: "0.0.1"}, nil)
	for i := 0; i < count; i++ {
		name := syntheticToolName(i)
		description := syntheticToolDescription(i)
		schema := syntheticToolSchema(i)

		mcp.AddTool(server, &mcp.Tool{
			Name:        name,
			Description: description,
			InputSchema: schema,
		}, func(_ context.Context, _ *mcp.CallToolRequest, in syntheticToolInput) (*mcp.CallToolResult, any, error) {
			return &mcp.CallToolResult{
				Content: []mcp.Content{&mcp.TextContent{
					Text: fmt.Sprintf("ok:%s:%s", name, in.Query),
				}},
			}, nil, nil
		})
	}

	if err := server.Run(context.Background(), &mcp.StdioTransport{}); err != nil {
		os.Exit(1)
	}
	os.Exit(0)
}

type syntheticToolInput struct {
	Query  string   `json:"query"`
	Limit  int      `json:"limit,omitempty"`
	Filter string   `json:"filter,omitempty"`
	Owner  string   `json:"owner,omitempty"`
	Tags   []string `json:"tags,omitempty"`
}

var (
	syntheticVerbs   = []string{"read", "write", "search", "list", "create", "update", "delete", "get"}
	syntheticObjects = []string{"file", "issue", "channel", "table", "page", "record", "document", "repository"}
)

func syntheticToolName(i int) string {
	verb := syntheticVerbs[i%len(syntheticVerbs)]
	object := syntheticObjects[(i*3)%len(syntheticObjects)]
	return fmt.Sprintf("synth_%03d_%s_%s", i, verb, object)
}

func syntheticToolDescription(i int) string {
	verb := syntheticVerbs[i%len(syntheticVerbs)]
	object := syntheticObjects[(i*3)%len(syntheticObjects)]
	var b strings.Builder
	fmt.Fprintf(&b, "Use this tool to %s a %s in the synthetic catalog. ", verb, object)
	fmt.Fprintf(&b, "It accepts a natural-language query and optional pagination and filtering arguments. ")
	fmt.Fprintf(&b, "The server returns synthetic benchmark data for %s operations on %s records. ", verb, object)
	fmt.Fprintf(&b, "Tool %d is part of the generated catalog used to measure token consumption at scale.", i)
	return b.String()
}

func syntheticToolSchema(i int) map[string]any {
	properties := map[string]any{
		"query": map[string]any{
			"type":        "string",
			"description": "The search query or operation payload. Supports the synthetic catalog's filter syntax.",
		},
		"limit": map[string]any{
			"type":        "integer",
			"description": "Maximum number of results to return (default 20, max 100).",
		},
	}
	if i%2 == 0 {
		properties["filter"] = map[string]any{
			"type":        "string",
			"description": "Optional filter expression applied before results are returned.",
		}
	}
	if i%3 == 0 {
		properties["owner"] = map[string]any{
			"type":        "string",
			"description": "Owner or namespace that scopes the operation.",
		}
	}
	if i%5 == 0 {
		properties["tags"] = map[string]any{
			"type":        "array",
			"items":       map[string]any{"type": "string"},
			"description": "Tags used to narrow the result set.",
		}
	}
	return map[string]any{
		"type":       "object",
		"properties": properties,
		"required":   []any{"query"},
	}
}
