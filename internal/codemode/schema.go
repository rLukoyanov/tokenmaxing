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

// ServerAPI is the part of an upstream server needed to describe its API.
type ServerAPI struct {
	Description string
	Tools       []*mcp.Tool
}

// GenerateTypeScript renders TypeScript declarations for the given servers.
// The output declares a global `servers` object whose properties are the
// upstream tools. Server and tool names are emitted as quoted keys, so names
// that are not valid identifiers remain callable with bracket notation.
func GenerateTypeScript(servers map[string]ServerAPI) string {
	names := make([]string, 0, len(servers))
	for name := range servers {
		names = append(names, name)
	}
	sort.Strings(names)

	g := &tsGenerator{usedNames: make(map[string]int)}
	var serverBodies []string
	for _, name := range names {
		serverBodies = append(serverBodies, g.serverBody(name, servers[name]))
	}

	var b strings.Builder
	b.WriteString("// tokenmaxing generated API. Call upstream tools as:\n")
	b.WriteString("//   const result = await servers[\"filesystem\"][\"read_file\"]({ \"path\": \"/tmp/a\" });\n")
	b.WriteString("// Each result is { text, structuredContent?, isError?, content? }.\n")
	b.WriteString("// Code runs in a Deno sandbox with no network or filesystem access.\n\n")

	b.WriteString("declare namespace Tokenmaxing {\n")
	b.WriteString("  interface CallResult {\n")
	b.WriteString("    text: string;\n")
	b.WriteString("    structuredContent?: unknown;\n")
	b.WriteString("    isError?: boolean;\n")
	b.WriteString("    content?: unknown[];\n")
	b.WriteString("  }\n")
	for _, named := range g.named {
		b.WriteString(named)
	}
	b.WriteString("}\n\n")

	b.WriteString("declare const servers: {\n")
	for i, body := range serverBodies {
		if i > 0 {
			b.WriteString("\n")
		}
		b.WriteString(body)
	}
	b.WriteString("};\n")
	return b.String()
}

type tsGenerator struct {
	named     []string
	usedNames map[string]int
}

// serverBody renders one property of the global `servers` object.
func (g *tsGenerator) serverBody(name string, api ServerAPI) string {
	var b strings.Builder
	if doc := docComment(api.Description, "  "); doc != "" {
		b.WriteString(doc)
	}
	fmt.Fprintf(&b, "  %s: {\n", tsKey(name))

	tools := make([]*mcp.Tool, len(api.Tools))
	copy(tools, api.Tools)
	sort.Slice(tools, func(i, j int) bool { return tools[i].Name < tools[j].Name })

	for _, tool := range tools {
		signature := g.toolSignature(name, tool)
		if signature == "" {
			continue
		}
		b.WriteString(signature)
	}
	b.WriteString("  };\n")
	return b.String()
}

// toolSignature renders one method of a server object and, when the input
// schema is an object, appends its named interface to g.named.
func (g *tsGenerator) toolSignature(server string, tool *mcp.Tool) string {
	var b strings.Builder
	if doc := docComment(tool.Description, "    "); doc != "" {
		b.WriteString(doc)
	}

	param := "input?: Record<string, unknown>"
	if iface := g.inputInterface(server, tool); iface != "" {
		param = "input: Tokenmaxing." + iface
	} else if schema := normalizeSchema(tool.InputSchema); schema != nil {
		if typ := g.schemaType(schema); typ != "unknown" {
			param = "input: " + typ
		}
	}
	fmt.Fprintf(&b, "    %s(%s): Promise<Tokenmaxing.CallResult>;\n", tsKey(tool.Name), param)
	return b.String()
}

// inputInterface names and records the top-level input type of a tool. It
// returns "" when the schema is absent or not an object.
func (g *tsGenerator) inputInterface(server string, tool *mcp.Tool) string {
	schema := normalizeSchema(tool.InputSchema)
	obj, ok := schemaObject(schema)
	if !ok {
		return ""
	}
	body := g.interfaceBody(obj)
	if body == "" {
		return ""
	}

	name := g.uniqueName(pascal(server) + pascal(tool.Name) + "Input")
	var b strings.Builder
	fmt.Fprintf(&b, "  interface %s {\n", name)
	b.WriteString(body)
	b.WriteString("  }\n")
	g.named = append(g.named, b.String())
	return name
}

// interfaceBody renders object properties for a named interface.
func (g *tsGenerator) interfaceBody(obj map[string]any) string {
	required := requiredSet(obj)
	props := propertyMap(obj)
	if len(props) == 0 {
		if addl := additionalProperties(obj); addl != "" {
			return "    [key: string]: " + addl + ";\n"
		}
		return "    [key: string]: unknown;\n"
	}

	keys := make([]string, 0, len(props))
	for key := range props {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	var b strings.Builder
	for _, key := range keys {
		prop, ok := mapValue(props[key])
		if !ok {
			continue
		}
		if doc := docComment(stringField(prop, "description"), "    "); doc != "" {
			b.WriteString(doc)
		}
		optional := "?"
		if required[key] {
			optional = ""
		}
		fmt.Fprintf(&b, "    %s%s: %s;\n", tsKey(key), optional, g.schemaType(prop))
	}
	if addl := additionalProperties(obj); addl != "" {
		fmt.Fprintf(&b, "    [key: string]: %s;\n", addl)
	}
	return b.String()
}

// schemaType renders a JSON Schema value as a TypeScript type.
func (g *tsGenerator) schemaType(schema any) string {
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
	if anyOf := unionMembers(m["anyOf"]); len(anyOf) > 0 {
		return strings.Join(anyOf, " | ")
	}
	if oneOf := unionMembers(m["oneOf"]); len(oneOf) > 0 {
		return strings.Join(oneOf, " | ")
	}
	if allOf, ok := sliceValue(m["allOf"]); ok && len(allOf) > 0 {
		parts := make([]string, 0, len(allOf))
		for _, member := range allOf {
			parts = append(parts, g.schemaType(member))
		}
		return strings.Join(parts, " & ")
	}

	switch value := m["type"].(type) {
	case string:
		return g.typed(m, value)
	case []any:
		parts := make([]string, 0, len(value))
		for _, item := range value {
			if name, ok := item.(string); ok {
				parts = append(parts, g.typed(m, name))
			}
		}
		if len(parts) == 0 {
			return "unknown"
		}
		return strings.Join(parts, " | ")
	}

	if _, ok := m["properties"]; ok {
		return inlineObject(m)
	}
	return "unknown"
}

func (g *tsGenerator) typed(m map[string]any, kind string) string {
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
				parts = append(parts, g.schemaType(item))
			}
			return "[" + strings.Join(parts, ", ") + "]"
		}
		inner := g.schemaType(items)
		if strings.Contains(inner, " | ") || strings.Contains(inner, " & ") {
			inner = "(" + inner + ")"
		}
		return inner + "[]"
	case "object":
		return inlineObject(m)
	default:
		return "unknown"
	}
}

// inlineObject renders a compact object type for nested values.
func inlineObject(m map[string]any) string {
	props := propertyMap(m)
	if len(props) == 0 {
		if addl := additionalProperties(m); addl != "" {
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

	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		prop, ok := mapValue(props[key])
		if !ok {
			continue
		}
		optional := "?"
		if required[key] {
			optional = ""
		}
		parts = append(parts, tsKey(key)+optional+": "+simpleSchemaType(prop))
	}
	if addl := additionalProperties(m); addl != "" {
		parts = append(parts, "[key: string]: "+addl)
	}
	return "{ " + strings.Join(parts, "; ") + " }"
}

// simpleSchemaType is schemaType without generator state; nested unions and
// arrays are rendered with the same rules but no named interfaces.
func simpleSchemaType(schema any) string {
	g := &tsGenerator{usedNames: map[string]int{}}
	return g.schemaType(schema)
}

func (g *tsGenerator) uniqueName(base string) string {
	if base == "" {
		base = "ToolInput"
	}
	count := g.usedNames[base]
	g.usedNames[base] = count + 1
	if count == 0 {
		return base
	}
	return base + strconv.Itoa(count+1)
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

func additionalProperties(m map[string]any) string {
	switch value := m["additionalProperties"].(type) {
	case bool:
		if value {
			return "unknown"
		}
	case map[string]any:
		g := &tsGenerator{usedNames: map[string]int{}}
		return g.schemaType(value)
	}
	return ""
}

func unionMembers(value any) []string {
	values, ok := sliceValue(value)
	if !ok {
		return nil
	}
	parts := make([]string, 0, len(values))
	for _, member := range values {
		parts = append(parts, simpleSchemaType(member))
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

// pascal converts an arbitrary server or tool name to PascalCase.
func pascal(s string) string {
	var b strings.Builder
	upper := true
	for _, r := range s {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			if upper {
				b.WriteRune(unicode.ToUpper(r))
				upper = false
			} else {
				b.WriteRune(r)
			}
		default:
			upper = true
		}
	}
	out := b.String()
	if out == "" {
		return "Tool"
	}
	if unicode.IsDigit(rune(out[0])) {
		out = "T" + out
	}
	return out
}

// docComment renders a JSDoc block at the given indentation.
func docComment(text, indent string) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	text = strings.ReplaceAll(text, "*/", "*\\/")
	var b strings.Builder
	b.WriteString(indent + "/**\n")
	for _, line := range strings.Split(text, "\n") {
		b.WriteString(indent + " * " + strings.TrimSpace(line) + "\n")
	}
	b.WriteString(indent + " */\n")
	return b.String()
}
