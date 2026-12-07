package gateway

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/rLukoyanov/tokenmaxing/internal/codemode"
)

const (
	defaultExecuteTimeout = 30 * time.Second
	maxExecuteTimeout     = 120 * time.Second
	maxAPIBytes           = 256 << 10
)

// registerCodeTools advertises the code-mode interface: an API lookup plus a
// sandboxed TypeScript runner.
func (g *Gateway) registerCodeTools() {
	mcp.AddTool(g.server, &mcp.Tool{
		Name: "get_api",
		Description: "Return TypeScript declarations for the tools of the named upstream servers. " +
			"Call this before execute. Each tool is called as await servers[server][tool](args); " +
			"results have the shape { text, structuredContent?, isError?, content? }. " +
			"With no servers, declarations for every connected server are returned. " +
			"Naming a disconnected server connects it on demand. " +
			"detail=\"brief\" (default) keeps short descriptions; detail=\"full\" copies the upstream prose.",
		Annotations: readOnlyAnnotations(),
	}, g.getAPI)

	mcp.AddTool(g.server, &mcp.Tool{
		Name: "execute",
		Description: "Run async TypeScript in a Deno sandbox. Network access is limited to the host:port of " +
			"configured HTTP upstream MCP servers; stdio-only setups have no network. Filesystem, env and " +
			"subprocess access are denied. Call tools through await servers[server][tool](args); use get_api for exact signatures. " +
			"Only output written with console.log/error is returned. Use Promise.all for parallel calls. " +
			"timeoutMs is optional (default 30000, max 120000).",
	}, g.execute)
}

// GetAPIInput is the input schema of get_api.
type GetAPIInput struct {
	Servers []string `json:"servers,omitempty" jsonschema:"upstream server names to describe; omit for all connected servers"`
	Tools   []string `json:"tools,omitempty" jsonschema:"optional exact tool names to include"`
	Detail  string   `json:"detail,omitempty" jsonschema:"description size: brief (default) or full"`
}

// GetAPIOutput is the output schema of get_api. The declarations are returned
// as text content; this struct only declares the shape and is left zero so the
// generated TypeScript is not serialized twice.
type GetAPIOutput struct {
	Types   string `json:"types,omitempty"`
	Message string `json:"message,omitempty"`
}

func (g *Gateway) getAPI(ctx context.Context, _ *mcp.CallToolRequest, input GetAPIInput) (*mcp.CallToolResult, GetAPIOutput, error) {
	docs, ok := apiDocs(input.Detail)
	if !ok {
		return errorResult(`detail must be "brief" or "full"`), GetAPIOutput{}, nil
	}

	names := dedupeStrings(input.Servers)
	if len(names) == 0 {
		names = g.registry.ConnectedServerNames()
	}

	var problems []string
	apis := make(map[string]codemode.ServerAPI, len(names))
	for _, name := range names {
		if _, ok := g.registry.Server(name); !ok {
			problems = append(problems, fmt.Sprintf("unknown server %q", name))
			continue
		}
		if err := g.ensure(ctx, name); err != nil {
			problems = append(problems, fmt.Sprintf("%s: %v", name, err))
			continue
		}
		tools, ok := g.registry.Tools(name)
		if !ok {
			continue
		}
		tools = filterTools(tools, input.Tools)
		if len(tools) == 0 && len(input.Tools) > 0 {
			problems = append(problems, fmt.Sprintf("%s: no tools matched %s", name, strings.Join(input.Tools, ", ")))
			continue
		}
		info, _ := g.registry.Server(name)
		apis[name] = codemode.ServerAPI{Description: info.Description, Tools: tools}
	}

	if len(apis) == 0 {
		message := "no upstream servers are connected; use search_servers to find one, then name it in get_api"
		if len(problems) > 0 {
			message = strings.Join(problems, "; ")
		}
		return textResult(message), GetAPIOutput{}, nil
	}

	types := codemode.GenerateTypeScriptWithDocs(apis, docs)
	if len(problems) > 0 {
		types = "// " + strings.Join(problems, "; ") + "\n" + types
	}
	if len(types) > maxAPIBytes {
		return errorResult(fmt.Sprintf(
			"generated API is %d bytes, limit is %d; request fewer servers or filter tools",
			len(types), maxAPIBytes)), GetAPIOutput{}, nil
	}
	return textResult(types), GetAPIOutput{}, nil
}

// ExecuteInput is the input schema of execute.
type ExecuteInput struct {
	Code      string `json:"code" jsonschema:"TypeScript code to execute; use await servers[server][tool](args) and console.log"`
	TimeoutMs int    `json:"timeoutMs,omitempty" jsonschema:"execution timeout in milliseconds (default 30000, max 120000)"`
}

func (g *Gateway) execute(ctx context.Context, _ *mcp.CallToolRequest, input ExecuteInput) (*mcp.CallToolResult, any, error) {
	if strings.TrimSpace(input.Code) == "" {
		return errorResult("code is required"), nil, nil
	}

	timeout := executeTimeout(input.TimeoutMs, g.options.CodeTimeout)
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	runner := &codemode.Runner{
		DenoPath:       g.options.DenoPath,
		Timeout:        g.options.CodeTimeout,
		MaxOutputBytes: g.options.MaxOutputBytes,
		AllowedHosts:   g.options.AllowedHosts,
	}
	output, err := runner.Run(runCtx, input.Code, g.toolManifest(), upstreamBridge{upstreams: g.upstreams})
	if err != nil {
		if errors.Is(err, codemode.ErrDenoNotFound) {
			return errorResult(err.Error()), nil, nil
		}
		return errorResult(strings.Join(nonEmpty(output.Text, fmt.Sprintf("execute failed: %v", err)), "\n\n")), nil, nil
	}

	switch {
	case output.TimedOut:
		text := strings.Join(nonEmpty(output.Text, fmt.Sprintf("execution timed out after %s", timeout)), "\n\n")
		return errorResult(text), nil, nil
	case output.Error != "":
		text := strings.Join(nonEmpty(output.Text, "Error: "+output.Error), "\n\n")
		return errorResult(text), nil, nil
	case output.Text == "":
		return textResult("(script completed with no output)"), nil, nil
	default:
		return textResult(output.Text), nil, nil
	}
}

// toolManifest maps each connected server to the tool names the sandbox may
// call.
func (g *Gateway) toolManifest() map[string][]string {
	manifest := make(map[string][]string)
	for _, name := range g.registry.ConnectedServerNames() {
		tools, ok := g.registry.Tools(name)
		if !ok {
			continue
		}
		names := make([]string, 0, len(tools))
		for _, tool := range tools {
			names = append(names, tool.Name)
		}
		sort.Strings(names)
		manifest[name] = names
	}
	return manifest
}

// upstreamBridge dispatches sandbox calls through the shared upstream pool.
type upstreamBridge struct {
	upstreams UpstreamProvider
}

func (b upstreamBridge) Call(ctx context.Context, server, tool string, args map[string]any) (*mcp.CallToolResult, error) {
	if b.upstreams == nil {
		return nil, errors.New("no upstream connections configured")
	}
	caller, err := b.upstreams.Ensure(ctx, server)
	if err != nil {
		return nil, fmt.Errorf("upstream server %q: %w", server, err)
	}
	result, err := caller.CallTool(ctx, tool, args)
	if err != nil {
		return nil, fmt.Errorf("call %q on %q: %w", tool, server, err)
	}
	return result, nil
}

func filterTools(tools []*mcp.Tool, names []string) []*mcp.Tool {
	if len(names) == 0 {
		return tools
	}
	wanted := make(map[string]bool, len(names))
	for _, name := range names {
		wanted[strings.ToLower(strings.TrimSpace(name))] = true
	}
	filtered := make([]*mcp.Tool, 0, len(tools))
	for _, tool := range tools {
		if wanted[strings.ToLower(tool.Name)] {
			filtered = append(filtered, tool)
		}
	}
	return filtered
}

func apiDocs(detail string) (codemode.Docs, bool) {
	switch strings.ToLower(strings.TrimSpace(detail)) {
	case "", "brief":
		return codemode.DefaultDocs, true
	case "full":
		return codemode.Docs{ToolLimit: -1, PropertyLimit: -1}, true
	default:
		return codemode.Docs{}, false
	}
}

func dedupeStrings(values []string) []string {
	seen := make(map[string]bool, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	return out
}

func executeTimeout(ms int, fallback time.Duration) time.Duration {
	if ms > 0 {
		timeout := time.Duration(ms) * time.Millisecond
		if timeout < time.Second {
			return time.Second
		}
		if timeout > maxExecuteTimeout {
			return maxExecuteTimeout
		}
		return timeout
	}
	switch {
	case fallback <= 0:
		return defaultExecuteTimeout
	case fallback > maxExecuteTimeout:
		return maxExecuteTimeout
	default:
		return fallback
	}
}

func textResult(text string) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}
}

func errorResult(text string) *mcp.CallToolResult {
	return &mcp.CallToolResult{
		IsError: true,
		Content: []mcp.Content{&mcp.TextContent{Text: text}},
	}
}

func nonEmpty(values ...string) []string {
	out := make([]string, 0, len(values))
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			out = append(out, value)
		}
	}
	return out
}
