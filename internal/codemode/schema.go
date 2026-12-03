// Package codemode turns upstream MCP tool schemas into a TypeScript API and
// runs model-written scripts in a sandboxed Deno process.
package codemode

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Docs controls how much of the upstream prose is copied into the generated
// API. A negative ToolLimit or PropertyLimit means "do not truncate"; zero
// means "omit this kind of description".
type Docs struct {
	ToolLimit     int
	PropertyLimit int
}

// DefaultDocs keeps enough context to pick tools and arguments without copying
// entire upstream manuals into the context. It keeps the first ~120 characters
// of each tool description and a ~40-character hint per property. Callers can
// request the full prose explicitly.
var DefaultDocs = Docs{ToolLimit: 120, PropertyLimit: 40}

// ServerAPI is the part of an upstream server needed to describe its API.
type ServerAPI struct {
	Description string
	Tools       []*mcp.Tool
}

// GenerateTypeScript renders a compact TypeScript declaration with DefaultDocs.
func GenerateTypeScript(servers map[string]ServerAPI) string {
	return GenerateTypeScriptWithDocs(servers, DefaultDocs)
}

// GenerateTypeScriptWithDocs renders a compact TypeScript declaration. Types
// are inlined instead of declared as named interfaces: the model only needs to
// read the API, and every named interface adds boilerplate tokens to the
// context.
func GenerateTypeScriptWithDocs(servers map[string]ServerAPI, docs Docs) string {
	names := make([]string, 0, len(servers))
	for name := range servers {
		names = append(names, name)
	}
	sort.Strings(names)

	var b strings.Builder
	b.WriteString("// tokenmaxing API. Call: await servers[\"filesystem\"][\"read_text_file\"]({ path: \"/tmp/a\" })\n")
	b.WriteString("// Every tool returns Promise<R>.\n")
	b.WriteString("type R = { text: string; structuredContent?: unknown; isError?: boolean; content?: unknown[] };\n")
	b.WriteString("declare const servers: {\n")

	for i, name := range names {
		if i > 0 {
			b.WriteString("\n")
		}
		b.WriteString(serverBody(name, servers[name], docs))
	}
	b.WriteString("};\n")
	return b.String()
}

func serverBody(name string, api ServerAPI, docs Docs) string {
	var b strings.Builder
	if doc := inlineDoc(api.Description, -1); doc != "" {
		b.WriteString("  " + doc + "\n")
	}
	fmt.Fprintf(&b, "  %s: {\n", tsKey(name))

	tools := make([]*mcp.Tool, len(api.Tools))
	copy(tools, api.Tools)
	sort.Slice(tools, func(i, j int) bool { return tools[i].Name < tools[j].Name })

	for _, tool := range tools {
		if doc := inlineDoc(tool.Description, docs.ToolLimit); doc != "" {
			b.WriteString("    " + doc + "\n")
		}
		fmt.Fprintf(&b, "    %s(%s): Promise<R>;\n", tsKey(tool.Name), parameter(tool, docs))
	}
	b.WriteString("  };\n")
	return b.String()
}

func parameter(tool *mcp.Tool, docs Docs) string {
	schema := normalizeSchema(tool.InputSchema)
	if schema == nil {
		return "input?: Record<string, unknown>"
	}
	if obj, ok := schemaObject(schema); ok {
		return "input: " + objectType(obj, docs)
	}
	if typ := schemaType(schema, docs); typ != "unknown" {
		return "input: " + typ
	}
	return "input?: Record<string, unknown>"
}

// objectType renders an object schema on one line, with compact docs.
func objectType(m map[string]any, docs Docs) string {
	props := propertyMap(m)
	if len(props) == 0 {
		if addl := additionalProperties(m, docs); addl != "" {
			return "{ [key: string]: " + addl + " }"
		}
		return "{ [key: string]: unknown }"
	}

	required := requiredSet(m)
	keys := make([]string, 0, len(props))
	for key := range props {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	parts := make([]string, 0, len(keys)+1)
	for _, key := range keys {
		prop, ok := mapValue(props[key])
		if !ok {
			continue
		}
		doc := inlineDoc(stringField(prop, "description"), docs.PropertyLimit)
		if doc != "" {
			doc += " "
		}
		optional := "?"
		if required[key] {
			optional = ""
		}
		parts = append(parts, doc+tsKey(key)+optional+": "+schemaType(prop, docs))
	}
	if addl := additionalProperties(m, docs); addl != "" {
		parts = append(parts, "[key: string]: "+addl)
	}
	return "{ " + strings.Join(parts, "; ") + " }"
}

// schemaType renders a JSON Schema value as a TypeScript type.
func schemaType(schema any, docs Docs) string {
	schema = normalizeSchema(schema)
	if schema == nil {
		return "unknown"
	}
	if b, ok := schema.(bool); ok {
		if b {
			return "unknown"
		}
		return "never"
	}

	m, ok := mapValue(schema)
	if !ok {
		return "unknown"
	}
	if _, ok := m["$ref"]; ok {
		return "unknown"
	}

	if value, ok := m["const"]; ok {
		return literal(value)
	}
	if values, ok := sliceValue(m["enum"]); ok && len(values) > 0 {
		parts := make([]string, 0, len(values))
		for _, value := range values {
			parts = append(parts, literal(value))
		}
		return strings.Join(parts, " | ")
	}
	if anyOf := unionMembers(m["anyOf"], docs); len(anyOf) > 0 {
		return strings.Join(anyOf, " | ")
	}
	if oneOf := unionMembers(m["oneOf"], docs); len(oneOf) > 0 {
		return strings.Join(oneOf, " | ")
	}
	if allOf, ok := sliceValue(m["allOf"]); ok && len(allOf) > 0 {
		parts := make([]string, 0, len(allOf))
		for _, member := range allOf {
			parts = append(parts, schemaType(member, docs))
		}
		return strings.Join(parts, " & ")
	}

	switch value := m["type"].(type) {
	case string:
		return typedType(m, value, docs)
	case []any:
		parts := make([]string, 0, len(value))
		for _, item := range value {
			if name, ok := item.(string); ok {
				parts = append(parts, typedType(m, name, docs))
			}
		}
		if len(parts) == 0 {
			return "unknown"
		}
		return strings.Join(parts, " | ")
	}

	if _, ok := m["properties"]; ok {
		return objectType(m, docs)
	}
	return "unknown"
}

func typedType(m map[string]any, kind string, docs Docs) string {
	switch kind {
	case "string":
		return "string"
	case "number", "integer":
		return "number"
	case "boolean":
		return "boolean"
	case "null":
		return "null"
	case "array":
		items := m["items"]
		if itemList, ok := sliceValue(items); ok {
			parts := make([]string, 0, len(itemList))
			for _, item := range itemList {
				parts = append(parts, schemaType(item, docs))
			}
			return "[" + strings.Join(parts, ", ") + "]"
		}
		inner := schemaType(items, docs)
		if strings.Contains(inner, " | ") || strings.Contains(inner, " & ") {
			inner = "(" + inner + ")"
		}
		return inner + "[]"
	case "object":
		return objectType(m, docs)
	default:
		return "unknown"
	}
}

func schemaObject(schema any) (map[string]any, bool) {
	m, ok := mapValue(schema)
	if !ok {
		return nil, false
	}
	switch m["type"] {
	case "object":
		return m, true
	case nil:
		if _, ok := m["properties"]; ok {
			return m, true
		}
	}
	return nil, false
}

func normalizeSchema(schema any) any {
	switch value := schema.(type) {
	case json.RawMessage:
		var out any
		if err := json.Unmarshal(value, &out); err == nil {
			return out
		}
	case []byte:
		var out any
		if err := json.Unmarshal(value, &out); err == nil {
			return out
		}
	}
	return schema
}

func mapValue(value any) (map[string]any, bool) {
	m, ok := value.(map[string]any)
	return m, ok
}

func sliceValue(value any) ([]any, bool) {
	s, ok := value.([]any)
	return s, ok
}

func stringField(m map[string]any, key string) string {
	s, _ := m[key].(string)
	return s
}

func propertyMap(m map[string]any) map[string]any {
	props, _ := mapValue(m["properties"])
	return props
}

func requiredSet(m map[string]any) map[string]bool {
	required := make(map[string]bool)
	values, _ := sliceValue(m["required"])
	for _, value := range values {
		if name, ok := value.(string); ok {
			required[name] = true
		}
	}
	return required
}

func additionalProperties(m map[string]any, docs Docs) string {
	switch value := m["additionalProperties"].(type) {
	case bool:
		if value {
			return "unknown"
		}
	case map[string]any:
		return schemaType(value, docs)
	}
	return ""
}

func unionMembers(value any, docs Docs) []string {
	values, ok := sliceValue(value)
	if !ok {
		return nil
	}
	parts := make([]string, 0, len(values))
	for _, member := range values {
		parts = append(parts, schemaType(member, docs))
	}
	return parts
}

func literal(value any) string {
	switch v := value.(type) {
	case string:
		return strconv.Quote(v)
	case bool:
		return strconv.FormatBool(v)
	case nil:
		return "null"
	case float64:
		return strconv.FormatFloat(v, 'g', -1, 64)
	case int:
		return strconv.Itoa(v)
	case json.Number:
		return v.String()
	default:
		return "unknown"
	}
}

// tsKey returns a property name suitable for a type literal. Identifiers are
// emitted bare so dot access works; everything else is quoted.
func tsKey(name string) string {
	if isIdentifier(name) {
		return name
	}
	return strconv.Quote(name)
}

func isIdentifier(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		if r == '_' || r == '$' || unicode.IsLetter(r) || (i > 0 && unicode.IsDigit(r)) {
			continue
		}
		return false
	}
	return true
}

// inlineDoc turns a description into a single-line JSDoc comment. A negative
// limit keeps the text as is, zero omits it, and a positive limit truncates at
// a sentence or word boundary.
func inlineDoc(text string, limit int) string {
	text = strings.Join(strings.Fields(text), " ")
	if text == "" || limit == 0 {
		return ""
	}
	if limit > 0 {
		text = truncateText(text, limit)
	}
	text = strings.ReplaceAll(text, "*/", "*\\/")
	return "/** " + text + " */"
}

func truncateText(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	cut := string(runes[:limit])
	if i := strings.LastIndexAny(cut, ".!?"); i > limit/2 {
		return strings.TrimSpace(cut[:i+1])
	}
	if i := strings.LastIndexByte(cut, ' '); i > 0 {
		cut = cut[:i]
	}
	return strings.TrimSpace(cut) + "…"
}
