package codemode

import (
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func tool(name, description string, schema any) *mcp.Tool {
	return &mcp.Tool{Name: name, Description: description, InputSchema: schema}
}

func generate(servers map[string]ServerAPI) string {
	return GenerateTypeScript(servers)
}

func TestGenerateTypeScriptInputInterface(t *testing.T) {
	out := generate(map[string]ServerAPI{
		"filesystem": {
			Description: "Local files",
			Tools: []*mcp.Tool{
				tool("read_file", "Read a file", map[string]any{
					"type": "object",
					"properties": map[string]any{
						"path":  map[string]any{"type": "string", "description": "Absolute path"},
						"limit": map[string]any{"type": "integer"},
					},
					"required": []any{"path"},
				}),
			},
		},
	})

	for _, want := range []string{
		`declare namespace Tokenmaxing {`,
		`interface CallResult {`,
		`interface FilesystemReadFileInput {`,
		`/**`,
		` * Absolute path`,
		`    path: string;`,
		`    limit?: number;`,
		`declare const servers: {`,
		`  filesystem: {`,
		`    read_file(input: Tokenmaxing.FilesystemReadFileInput): Promise<Tokenmaxing.CallResult>;`,
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("generated TypeScript missing %q:\n%s", want, out)
		}
	}
}

func TestGenerateTypeScriptTypes(t *testing.T) {
	tests := []struct {
		name   string
		schema any
		want   string
	}{
		{
			name:   "enum",
			schema: map[string]any{"type": "object", "properties": map[string]any{"mode": map[string]any{"type": "string", "enum": []any{"fast", "slow"}}}},
			want:   `mode?: "fast" | "slow";`,
		},
		{
			name:   "const",
			schema: map[string]any{"type": "object", "properties": map[string]any{"kind": map[string]any{"const": "file"}}},
			want:   `kind?: "file";`,
		},
		{
			name: "anyOf",
			schema: map[string]any{"type": "object", "properties": map[string]any{
				"target": map[string]any{"anyOf": []any{
					map[string]any{"type": "string"},
					map[string]any{"type": "number"},
				}},
			}},
			want: `target?: string | number;`,
		},
		{
			name: "allOf",
			schema: map[string]any{"type": "object", "properties": map[string]any{
				"value": map[string]any{"allOf": []any{
					map[string]any{"type": "string"},
					map[string]any{"type": "object", "properties": map[string]any{"x": map[string]any{"type": "boolean"}}},
				}},
			}},
			want: `value?: string & { x?: boolean };`,
		},
		{
			name: "array of objects",
			schema: map[string]any{"type": "object", "properties": map[string]any{
				"items": map[string]any{"type": "array", "items": map[string]any{
					"type":       "object",
					"properties": map[string]any{"name": map[string]any{"type": "string"}},
				}},
			}},
			want: `items?: { name?: string }[];`,
		},
		{
			name: "array of union needs parens",
			schema: map[string]any{"type": "object", "properties": map[string]any{
				"items": map[string]any{"type": "array", "items": map[string]any{
					"anyOf": []any{map[string]any{"type": "string"}, map[string]any{"type": "null"}},
				}},
			}},
			want: `items?: (string | null)[];`,
		},
		{
			name:   "multi type",
			schema: map[string]any{"type": "object", "properties": map[string]any{"id": map[string]any{"type": []any{"string", "number"}}}},
			want:   `id?: string | number;`,
		},
		{
			name:   "unknown ref",
			schema: map[string]any{"type": "object", "properties": map[string]any{"thing": map[string]any{"$ref": "#/defs/Thing"}}},
			want:   `thing?: unknown;`,
		},
		{
			name:   "additional properties",
			schema: map[string]any{"type": "object", "properties": map[string]any{"name": map[string]any{"type": "string"}}, "additionalProperties": true},
			want:   `[key: string]: unknown;`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out := generate(map[string]ServerAPI{
				"server": {Tools: []*mcp.Tool{tool("do", "Do a thing", tt.schema)}},
			})
			if !strings.Contains(out, tt.want) {
				t.Fatalf("generated TypeScript missing %q:\n%s", tt.want, out)
			}
		})
	}
}

func TestGenerateTypeScriptNonObjectInput(t *testing.T) {
	out := generate(map[string]ServerAPI{
		"server": {Tools: []*mcp.Tool{tool("query", "Query", map[string]any{"type": "string"})}},
	})
	want := `query(input: string): Promise<Tokenmaxing.CallResult>;`
	if !strings.Contains(out, want) {
		t.Fatalf("generated TypeScript missing %q:\n%s", want, out)
	}
}

func TestGenerateTypeScriptMissingSchema(t *testing.T) {
	out := generate(map[string]ServerAPI{
		"server": {Tools: []*mcp.Tool{tool("ping", "Ping", nil)}},
	})
	want := `ping(input?: Record<string, unknown>): Promise<Tokenmaxing.CallResult>;`
	if !strings.Contains(out, want) {
		t.Fatalf("generated TypeScript missing %q:\n%s", want, out)
	}
}

func TestGenerateTypeScriptQuotesNonIdentifiers(t *testing.T) {
	out := generate(map[string]ServerAPI{
		"my-server": {Tools: []*mcp.Tool{tool("read-file", "Read", map[string]any{
			"type":       "object",
			"properties": map[string]any{"a-b": map[string]any{"type": "string"}},
		})}},
	})
	for _, want := range []string{
		`  "my-server": {`,
		`"read-file"(input: Tokenmaxing.MyServerReadFileInput)`,
		`    "a-b"?: string;`,
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("generated TypeScript missing %q:\n%s", want, out)
		}
	}
}

func TestGenerateTypeScriptIsDeterministic(t *testing.T) {
	servers := map[string]ServerAPI{
		"zeta":  {Tools: []*mcp.Tool{tool("b", "", nil), tool("a", "", nil)}},
		"alpha": {Tools: []*mcp.Tool{tool("c", "", nil)}},
	}
	first := generate(servers)
	for i := 0; i < 5; i++ {
		if got := generate(servers); got != first {
			t.Fatalf("GenerateTypeScript is not deterministic:\nfirst:\n%s\nlater:\n%s", first, got)
		}
	}
	if strings.Index(first, `"alpha"`) > strings.Index(first, `"zeta"`) {
		t.Fatalf("servers are not sorted:\n%s", first)
	}
}

func TestGenerateTypeScriptEscapesDocComment(t *testing.T) {
	out := generate(map[string]ServerAPI{
		"server": {Tools: []*mcp.Tool{tool("do", "ends */ here", nil)}},
	})
	if strings.Contains(out, "ends */ here") {
		t.Fatalf("doc comment was not escaped:\n%s", out)
	}
}
