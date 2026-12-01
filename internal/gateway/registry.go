// Package gateway exposes tokenmaxing's code-mode tools to MCP clients.
package gateway

import (
	"sort"
	"strings"
	"sync"
	"unicode"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/rLukoyanov/tokenmaxing/internal/config"
)

const (
	defaultLimit = 5
	maxLimit     = 50
)

// ServerInfo is the compact description of an upstream server returned by
// search_servers.
type ServerInfo struct {
	Name        string           `json:"name"`
	Description string           `json:"description,omitempty"`
	Transport   config.Transport `json:"transport"`
	AutoConnect bool             `json:"autoConnect"`
	Connected   bool             `json:"connected"`
	ToolCount   int              `json:"toolCount"`
	Error       string           `json:"error,omitempty"`
}

type serverEntry struct {
	info  ServerInfo
	tools []*mcp.Tool
}

// Registry is an in-memory index of upstream servers and their tools.
// It is safe for concurrent use.
type Registry struct {
	mu      sync.RWMutex
	servers map[string]*serverEntry
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry {
	return &Registry{servers: make(map[string]*serverEntry)}
}

// AddServer records a configured server before it is connected.
func (r *Registry) AddServer(name string, transport config.Transport, description string, autoConnect bool) {
	r.mu.Lock()
	defer r.mu.Unlock()

	entry := r.ensure(name)
	entry.info.Name = name
	entry.info.Transport = transport
	entry.info.Description = description
	entry.info.AutoConnect = autoConnect
}

// MarkConnected records a successful connection and indexes the server's tools.
func (r *Registry) MarkConnected(name string, tools []*mcp.Tool) {
	r.mu.Lock()
	defer r.mu.Unlock()

	entry := r.ensure(name)
	entry.info.Connected = true
	entry.info.ToolCount = len(tools)
	entry.info.Error = ""
	entry.tools = tools
}

// MarkError records that a configured server could not be connected.
func (r *Registry) MarkError(name string, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	entry := r.ensure(name)
	entry.info.Connected = false
	entry.info.ToolCount = 0
	entry.info.Error = err.Error()
	entry.tools = nil
}

// Server returns the summary of a named server.
func (r *Registry) Server(name string) (ServerInfo, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	entry, ok := r.servers[name]
	if !ok {
		return ServerInfo{}, false
	}
	return entry.info, true
}

// Tools returns a copy of the indexed tools of a server. The second result is
// false when the server is unknown.
func (r *Registry) Tools(server string) ([]*mcp.Tool, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	entry, ok := r.servers[server]
	if !ok {
		return nil, false
	}
	tools := make([]*mcp.Tool, len(entry.tools))
	copy(tools, entry.tools)
	return tools, true
}

// ConnectedServerNames returns the names of servers with an active tool index,
// sorted alphabetically.
func (r *Registry) ConnectedServerNames() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()

	names := make([]string, 0, len(r.servers))
	for name, entry := range r.servers {
		if entry.info.Connected {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

// Servers returns all known servers sorted by name.
func (r *Registry) Servers() []ServerInfo {
	r.mu.RLock()
	defer r.mu.RUnlock()

	out := make([]ServerInfo, 0, len(r.servers))
	for _, entry := range r.servers {
		out = append(out, entry.info)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// SearchServers ranks servers by how well their name and description match
// query. An empty query returns all servers sorted by name.
func (r *Registry) SearchServers(query string, limit int) []ServerInfo {
	r.mu.RLock()
	defer r.mu.RUnlock()

	type scored struct {
		info  ServerInfo
		score int
	}

	matches := make([]scored, 0, len(r.servers))
	for _, entry := range r.servers {
		score := matchScore(query,
			weightedText{entry.info.Name, 3},
			weightedText{entry.info.Description, 1},
		)
		if query != "" && score == 0 {
			continue
		}
		matches = append(matches, scored{info: entry.info, score: score})
	}

	sort.Slice(matches, func(i, j int) bool {
		if matches[i].score != matches[j].score {
			return matches[i].score > matches[j].score
		}
		return matches[i].info.Name < matches[j].info.Name
	})

	matches = trimToLimit(matches, limit)
	out := make([]ServerInfo, len(matches))
	for i, match := range matches {
		out[i] = match.info
	}
	return out
}

func (r *Registry) ensure(name string) *serverEntry {
	entry, ok := r.servers[name]
	if !ok {
		entry = &serverEntry{info: ServerInfo{Name: name}}
		r.servers[name] = entry
	}
	return entry
}

type weightedText struct {
	text   string
	weight int
}

// matchScore returns a relevance score for query against fields. A whole-query
// substring match is worth three times a single token match.
func matchScore(query string, fields ...weightedText) int {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return 0
	}

	tokens := tokenize(q)
	score := 0
	for _, field := range fields {
		text := strings.ToLower(field.text)
		if text == "" {
			continue
		}
		if strings.Contains(text, q) {
			score += 3 * field.weight
		}
		for _, token := range tokens {
			if strings.Contains(text, token) {
				score += field.weight
			}
		}
	}
	return score
}

func tokenize(s string) []string {
	seen := make(map[string]struct{})
	var tokens []string
	for _, token := range strings.FieldsFunc(s, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r)
	}) {
		if _, ok := seen[token]; ok {
			continue
		}
		seen[token] = struct{}{}
		tokens = append(tokens, token)
	}
	return tokens
}

func trimToLimit[T any](items []T, limit int) []T {
	limit = limitOrDefault(limit)
	if len(items) > limit {
		return items[:limit]
	}
	return items
}

func limitOrDefault(limit int) int {
	switch {
	case limit <= 0:
		return defaultLimit
	case limit > maxLimit:
		return maxLimit
	default:
		return limit
	}
}
