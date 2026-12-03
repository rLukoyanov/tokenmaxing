package gateway

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const instructions = "Upstream tools are exposed as a TypeScript API. Use search_servers to find a server, " +
	"get_api to read the TypeScript declarations for its tools, and execute to run async TypeScript that calls " +
	"servers[server][tool](args). Sandboxed code can reach only the host:port of configured HTTP upstream " +
	"servers, if any; stdio upstreams and all other hosts are unreachable. Filesystem and subprocess access " +
	"are denied. Only console output is returned. " +
	"Servers with autoConnect disabled are connected when you request their API."

// Options configures the code-mode gateway.
type Options struct {
	// DenoPath is the deno executable used by execute.
	DenoPath string
	// CodeTimeout bounds one execute run; zero uses the runner default.
	CodeTimeout time.Duration
	// MaxOutputBytes caps captured console output.
	MaxOutputBytes int
	// AllowedHosts limits sandbox network access to these host:port pairs.
	// They are derived from configured HTTP upstream MCP servers.
	AllowedHosts []string
}

// Gateway exposes a typed API and a sandboxed executor over MCP. Upstream
// tools are not listed directly; the model reads generated TypeScript
// declarations and runs a script that calls them.
type Gateway struct {
	registry  *Registry
	upstreams UpstreamProvider
	server    *mcp.Server
	options   Options
}

// New builds a gateway that exposes search_servers, get_api and execute. The
// upstreams provider may be nil, in which case only already-indexed data is
// searchable and execute cannot call upstream tools.
func New(version string, registry *Registry, upstreams UpstreamProvider) *Gateway {
	return NewWithOptions(version, registry, upstreams, Options{})
}

// NewWithOptions builds a gateway with the given code-mode options.
func NewWithOptions(version string, registry *Registry, upstreams UpstreamProvider, opts Options) *Gateway {
	if registry == nil {
		registry = NewRegistry()
	}

	server := mcp.NewServer(&mcp.Implementation{
		Name:        "tokenmaxing",
		Title:       "tokenmaxing",
		Description: "Proxy that exposes upstream MCP tools as a TypeScript API executed in a sandbox",
		Version:     version,
	}, &mcp.ServerOptions{Instructions: instructions})

	g := &Gateway{registry: registry, upstreams: upstreams, server: server, options: opts}
	g.registerSearchServers()
	g.registerCodeTools()
	return g
}

// registerSearchServers registers the server lookup used to orient the model
// before it asks for an API.
func (g *Gateway) registerSearchServers() {
	mcp.AddTool(g.server, &mcp.Tool{
		Name: "search_servers",
		Description: "Search the upstream MCP servers configured for this proxy by name and description. " +
			"Returns compact summaries. Start here when you need a capability and do not know which server provides it. " +
			"Servers with connected=false can still be used: name them in get_api to connect on demand.",
		Annotations: readOnlyAnnotations(),
	}, g.searchServers)
}

// Server returns the MCP server exposing the code-mode tools.
func (g *Gateway) Server() *mcp.Server {
	return g.server
}

// Run serves the gateway over the given transport until ctx is cancelled.
func (g *Gateway) Run(ctx context.Context, transport mcp.Transport) error {
	return g.server.Run(ctx, transport)
}

// ensure connects a named upstream if it is not connected yet.
func (g *Gateway) ensure(ctx context.Context, server string) error {
	info, ok := g.registry.Server(server)
	if !ok {
		return fmt.Errorf("unknown upstream server %q", server)
	}
	if info.Connected {
		return nil
	}
	if g.upstreams == nil {
		return errors.New("no upstream connections configured")
	}
	_, err := g.upstreams.Ensure(ctx, server)
	return err
}

// SearchServersInput is the input schema of search_servers.
type SearchServersInput struct {
	Query string `json:"query" jsonschema:"capability you are looking for, in natural language"`
	Limit int    `json:"limit,omitempty" jsonschema:"maximum number of results to return (default 5, max 50)"`
}

// SearchServersOutput is the output schema of search_servers.
type SearchServersOutput struct {
	Servers []ServerInfo `json:"servers"`
	Message string       `json:"message,omitempty"`
}

func (g *Gateway) searchServers(_ context.Context, _ *mcp.CallToolRequest, input SearchServersInput) (*mcp.CallToolResult, SearchServersOutput, error) {
	servers := g.registry.SearchServers(input.Query, input.Limit)
	if len(servers) == 0 {
		return nil, SearchServersOutput{
			Servers: []ServerInfo{},
			Message: "no upstream servers matched; try broader terms or an empty query to list all servers",
		}, nil
	}
	return nil, SearchServersOutput{Servers: servers}, nil
}

// readOnlyAnnotations marks a tool as side-effect free.
func readOnlyAnnotations() *mcp.ToolAnnotations {
	destructive := false
	openWorld := false
	return &mcp.ToolAnnotations{
		ReadOnlyHint:    true,
		IdempotentHint:  true,
		DestructiveHint: &destructive,
		OpenWorldHint:   &openWorld,
	}
}
