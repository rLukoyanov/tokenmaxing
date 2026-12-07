package harness

import (
	"encoding/json"
	"strings"
	"testing"
)

func decodeLoose(t *testing.T, data []byte) map[string]json.RawMessage {
	t.Helper()
	var top map[string]json.RawMessage
	if err := json.Unmarshal(stripJSONC(data), &top); err != nil {
		t.Fatalf("rewritten file is not valid JSONC: %v\n%s", err, data)
	}
	return top
}

func TestDocumentReplacePreservesRest(t *testing.T) {
	src := []byte(`// keep me
{
  "zeta": 1,
  /* side */ "mcpServers": {
    "old": {"command": "old"}
  },
  "alpha": "last"
}
`)
	doc, err := parseDocument(src)
	if err != nil {
		t.Fatalf("parseDocument() error = %v", err)
	}

	out := doc.replace("mcpServers", []byte("{\n  \"tokenmaxing\": {\n    \"command\": \"tm\"\n  }\n}"))
	text := string(out)

	for _, want := range []string{"// keep me", "/* side */", `"zeta"`, `"alpha"`, `"tokenmaxing"`} {
		if !strings.Contains(text, want) {
			t.Errorf("output is missing %q:\n%s", want, text)
		}
	}
	if !strings.Contains(text, "\"mcpServers\": {\n    \"tokenmaxing\": {") {
		t.Errorf("replacement was not indented to match the file:\n%s", text)
	}
	if strings.Contains(text, `"old"`) {
		t.Errorf("output still contains the removed server:\n%s", text)
	}

	zeta := strings.Index(text, `"zeta"`)
	mcp := strings.Index(text, `"mcpServers"`)
	alpha := strings.Index(text, `"alpha"`)
	if !(zeta < mcp && mcp < alpha) {
		t.Errorf("top-level key order changed, got indexes zeta=%d mcpServers=%d alpha=%d:\n%s", zeta, mcp, alpha, text)
	}

	top := decodeLoose(t, out)
	var servers map[string]json.RawMessage
	if err := json.Unmarshal(top["mcpServers"], &servers); err != nil {
		t.Fatalf("mcpServers is invalid: %v", err)
	}
	if len(servers) != 1 {
		t.Fatalf("mcpServers has %d entries, want 1", len(servers))
	}
	if _, ok := servers["tokenmaxing"]; !ok {
		t.Fatalf("mcpServers = %s, want tokenmaxing entry", top["mcpServers"])
	}
}

func TestDocumentInsertMissingKey(t *testing.T) {
	tests := []struct {
		name string
		src  string
	}{
		{name: "multiline", src: "{\n  \"a\": 1\n}\n"},
		{name: "compact", src: `{"a":1}`},
		{name: "empty", src: `{}`},
		{name: "empty spaced", src: `{  }`},
		{name: "crlf", src: "{\r\n  \"a\": 1\r\n}\r\n"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			doc, err := parseDocument([]byte(tt.src))
			if err != nil {
				t.Fatalf("parseDocument() error = %v", err)
			}
			out := doc.replace("mcpServers", []byte(`{"tokenmaxing":{"command":"tm"}}`))
			top := decodeLoose(t, out)
			if _, ok := top["mcpServers"]; !ok {
				t.Fatalf("mcpServers was not inserted: %s", out)
			}
			if !strings.Contains(string(out), "\n  \"mcpServers\": {") {
				t.Errorf("inserted key is not on its own indented line:\n%q", out)
			}
			if tt.name == "crlf" && strings.Contains(strings.ReplaceAll(string(out), "\r\n", ""), "\n") {
				t.Errorf("CRLF file gained bare newlines:\n%q", out)
			}
		})
	}
}

func TestStripJSONCAcceptsCommentsAndTrailingCommas(t *testing.T) {
	src := []byte(`{
  // line comment
  "a": 1,
  /* block
     comment */
  "b": [1, 2,],
  "c": "// not a comment",
}`)
	clean := stripJSONC(src)
	if len(clean) != len(src) {
		t.Fatalf("stripJSONC changed the length: got %d, want %d", len(clean), len(src))
	}
	if !json.Valid(clean) {
		t.Fatalf("stripJSONC output is not valid JSON:\n%s", clean)
	}
	var got map[string]any
	if err := json.Unmarshal(clean, &got); err != nil {
		t.Fatal(err)
	}
	if got["c"] != "// not a comment" {
		t.Errorf("string contents were touched: %v", got["c"])
	}
}

func TestParseDocumentRejectsNonObject(t *testing.T) {
	if _, err := parseDocument([]byte(`[1, 2]`)); err == nil {
		t.Fatal("parseDocument(array) = nil, want error")
	}
	if _, err := parseDocument([]byte(`{"a": 1} {"b": 2}`)); err == nil {
		t.Fatal("parseDocument(trailing data) = nil, want error")
	}
}
