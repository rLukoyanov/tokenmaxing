# tokenmaxing

A proxy for MCP (Model Context Protocol) that reduces token consumption by hiding
upstream tools behind a small set of discovery tools.

Instead of exposing every tool of every connected MCP server, `tokenmaxing`
advertises only four tools. The model searches for what it needs, reads the
schema, and then calls the upstream tool — all through the proxy.

## Features

- Speaks MCP to the client over stdio.
- Connects to any number of upstream MCP servers over stdio (`command`) or
  HTTP (`url`).
- Exposes four meta-tools instead of the full upstream tool catalog:
  - `search_servers` — find an upstream server by capability.
  - `search_tools` — find tools by name or description.
  - `get_tool_details` — read a tool's full input schema.
  - `call_tool` — invoke an upstream tool and relay the result unchanged.
- Connects servers at startup or lazily, per server (`autoConnect`).
- A broken upstream does not take the proxy down: it is reported as
  disconnected with its error.
- Optional **code mode**: converts upstream tool schemas into a TypeScript API
  and runs model-written code in a Deno sandbox (`search_servers`, `get_api`,
  `execute`). Multiple upstream calls can be chained inside one script without
  passing intermediate results through the model context.

## Quick start

Build the binary:

```bash
git clone https://github.com/rLukoyanov/tokenmaxing.git
cd tokenmaxing
go build -o tokenmaxing .
```

Write a proxy configuration listing upstream MCP servers:

```json
{
  "mcpServers": {
    "filesystem": {
      "command": "npx",
      "args": ["-y", "@modelcontextprotocol/server-filesystem", "/tmp"],
      "env": { "LOG_LEVEL": "warn" },
      "description": "Local filesystem access"
    },
    "github": {
      "url": "https://example.com/mcp",
      "headers": { "Authorization": "Bearer ..." },
      "description": "GitHub repositories and issues",
      "autoConnect": false
    }
  }
}
```

Validate it:

```bash
./tokenmaxing config validate --config ./config.json
# config.json: ok, 2 MCP server(s) configured, codeMode=off
```

## Connecting a client

The client launches `tokenmaxing serve` as a normal stdio MCP server. Use
absolute paths for both the binary and the configuration file.

Claude Desktop (`~/Library/Application Support/Claude/claude_desktop_config.json`
on macOS):

```json
{
  "mcpServers": {
    "tokenmaxing": {
      "command": "/path/to/tokenmaxing",
      "args": ["serve", "--config", "/path/to/config.json"]
    }
  }
}
```

Claude Code:

```bash
claude mcp add tokenmaxing -- /path/to/tokenmaxing serve --config /path/to/config.json
```

Restart the client and confirm the server is listed (`claude mcp list`).

## Configuration

The configuration file is JSON and compatible with Claude Desktop's
`mcpServers` format. Unknown fields are ignored, so existing Claude
configurations can be reused.

```json
{
  "codeMode": "off",
  "denoPath": "deno",
  "mcpServers": {
    "<name>": {
      "command": "npx",
      "args": ["-y", "some-mcp-server"],
      "env": { "KEY": "value" },
      "description": "What this server provides",
      "autoConnect": true
    },
    "<remote-name>": {
      "url": "https://example.com/mcp",
      "headers": { "Authorization": "Bearer ..." },
      "description": "What this server provides",
      "autoConnect": false
    }
  }
}
```

Top-level fields:

| Field | Description |
|---|---|
| `codeMode` | `off` (default), `only`, or `alongside`. Selects the interface described in [Code mode](#code-mode). |
| `denoPath` | Path to the Deno executable used by code mode. Defaults to `deno` from `PATH`. |

Per-server fields:

| Field | Applies to | Description |
|---|---|---|
| `command` | stdio | Executable that starts a local MCP server. |
| `args` | stdio | Arguments for `command`. |
| `env` | stdio | Extra environment variables for `command`. |
| `url` | HTTP | Endpoint of a remote MCP server (`http` or `https`). |
| `headers` | HTTP | Headers added to every request to the remote server. |
| `description` | both | Human-readable description used by `search_servers`. |
| `autoConnect` | both | Connect at startup. Defaults to `true`. |

Exactly one of `command` or `url` must be set per server. Server names must be
non-empty and unique (they are JSON object keys).

### Path resolution

The configuration file is looked up in this order:

1. `--config <path>`
2. `TOKENMAXING_CONFIG` environment variable
3. `<user config dir>/tokenmaxing/config.json`
   (on macOS: `~/Library/Application Support/tokenmaxing/config.json`)

### autoConnect

- `true` or omitted — the server is connected during startup and its tools are
  indexed immediately. `search_tools` finds its tools without naming the server.
- `false` — the server is not connected at startup and its tools are not
  requested. It still appears in `search_servers` with `connected: false`.
  It connects on demand when the model names it in `search_tools(server=...)`,
  `get_tool_details(server=...)`, or `call_tool`.

## Tools

### `search_servers`

```json
{ "query": "filesystem", "limit": 5 }
```

Returns compact server summaries: `name`, `description`, `transport`,
`autoConnect`, `connected`, `toolCount`, and `error` if the connection failed.
An empty query lists all servers, up to `limit`.

### `search_tools`

```json
{ "query": "read a file", "server": "filesystem", "limit": 5 }
```

Returns tools across connected servers: `server`, `name`, `description`.
`server` narrows the search and connects an on-demand server first. Without
`server`, only already connected servers are searched.

### `get_tool_details`

```json
{ "tool": "read_file", "server": "filesystem" }
```

Returns the full `inputSchema`. An exact, case-insensitive name match is
preferred; otherwise tools whose name contains the query are returned.

### `call_tool`

```json
{
  "server": "filesystem",
  "tool": "read_file",
  "arguments": { "path": "/tmp/notes.txt" }
}
```

Connects the server if needed and returns the upstream result unchanged,
including `content`, `structuredContent`, and `isError`.

### Typical flow

```
search_servers   {"query": "filesystem"}
  → filesystem: connected=true, toolCount=2

search_tools     {"query": "read", "server": "filesystem"}
  → filesystem/read_file

get_tool_details {"tool": "read_file", "server": "filesystem"}
  → full inputSchema

call_tool        {"server": "filesystem", "tool": "read_file",
                  "arguments": {"path": "/tmp/notes.txt"}}
  → upstream result
```

## Code mode

Code mode replaces direct tool calling with a generated TypeScript API and a
sandboxed executor, following Cloudflare's
[Code Mode](https://blog.cloudflare.com/code-mode/) approach. Instead of
discovering a tool, reading its schema, and calling it over several model
turns, the model reads the TypeScript declarations once and writes a script
that makes all the calls. Intermediate results stay inside the script and never
re-enter the model context.

### Requirements

Deno is not bundled. Install it and make sure `deno` is on `PATH` (or set
`denoPath` / `--deno`):

```bash
brew install deno          # macOS
deno --version
```

Code mode is off by default. Enable it in the config:

```json
{ "codeMode": "only", "mcpServers": { "...": {} } }
```

or on the command line (overrides the config):

```bash
./tokenmaxing serve --config ./config.json --code-mode only
./tokenmaxing serve --config ./config.json --code-mode only --deno /opt/homebrew/bin/deno
```

`serve` fails at startup with a clear error if code mode is enabled and Deno
cannot be found. This matters for GUI-launched MCP clients with a minimal
`PATH`; use an absolute `--deno` path there.

### Tool matrix

| Mode | Advertised tools |
|---|---|
| `off` (default) | `search_servers`, `search_tools`, `get_tool_details`, `call_tool` |
| `only` | `search_servers`, `get_api`, `execute` |
| `alongside` | all six tools above |

### `get_api`

Returns TypeScript declarations for the requested servers. It connects
`autoConnect: false` servers on demand, like the discovery tools do. Omitting
`servers` describes every connected server; `tools` filters by exact name.

```json
{ "servers": ["filesystem"] }
```

The result is text such as:

```ts
declare const servers: {
  filesystem: {
    /** Read a file from disk */
    read_file(input: Tokenmaxing.FilesystemReadFileInput): Promise<Tokenmaxing.CallResult>;
  };
};
```

Non-identifier server or tool names are declared as quoted properties and are
called with bracket notation: `servers["my-server"]["read-file"]({...})`.

### `execute`

Runs async TypeScript in a fresh Deno process:

```json
{
  "code": "const r = await servers.filesystem.read_file({ path: \"/tmp/notes.txt\" });\nconsole.log(r.text);",
  "timeoutMs": 30000
}
```

- Tools return Promises, so `Promise.all` works and calls run in parallel.
- Results have the shape `{ text, structuredContent?, isError?, content? }`;
  `text` joins all text blocks.
- Only `console.log/info/warn/error/debug` output is returned. The value of
  `return` and the final expression are not returned.
- TypeScript type annotations are stripped by Deno; `import`, `export`,
  `require`, `Deno.*`, and dynamic `import(...)` are rejected. Call upstream
  tools through `servers[...]` instead.
- `timeoutMs` defaults to 30000 and is clamped to 120000. Each run has a
  100-call limit.
- `get_api` output is capped at 256 KiB; request fewer servers or filter with
  `tools` when a catalog is larger.
- The tool result is marked as an error when the script throws, the deadline
  passes, or the sandbox cannot start.

### Security model

Each `execute` call gets a new Deno process with **all permissions denied**:
no network, filesystem reads or writes, environment access, subprocesses, or
FFI. The only way out is the `servers` bridge back to the proxy, which holds
the upstream credentials. The `Deno` global is hidden from user code, `eval`
and `Function` are disabled, the protocol uses marker-prefixed JSON lines, and
output is capped at 64 KiB.
Scripts are written to a `0700` temporary directory, removed after the run,
and killed at the deadline.

Residual risks: the sandbox is bounded by the timeout, not by a memory limit;
and it trusts the local `deno` binary on `PATH` (pin it with `denoPath` if
needed).

### Typical flow

```
search_servers   {"query": "filesystem"}
  → filesystem: connected=true, toolCount=2

get_api          {"servers": ["filesystem"]}
  → TypeScript declarations

execute          {"code": "const a = await servers.filesystem.read_file({path:\"/tmp/a\"});\nconst b = await servers.filesystem.read_file({path:\"/tmp/b\"});\nconsole.log(a.text.length, b.text.length)", "timeoutMs": 30000}
  → console output
```

## Logging and troubleshooting

- Logs go to **stderr**; stdout is reserved for the MCP protocol. They appear in
  the client's MCP server logs.
- Add `-v` for debug-level logging:
  ```bash
  ./tokenmaxing serve --config ./config.json -v
  ```
- On startup the proxy logs each connection attempt:
  ```
  level=INFO msg="connected upstream server" server=filesystem tools=2
  level=WARN msg="upstream server unavailable" server=dead error="..."
  ```
- `no upstream MCP servers could be connected` — every configured server failed;
  check `config validate` and each server's `command`/`url`.
- A server that fails to connect stays visible in `search_servers` with
  `connected: false` and the error text.

## Limitations

- Tool lists are captured when a server connects; changes are not refreshed
  automatically. Restart the proxy after changing an upstream's tools.
- `call_tool` relays results unchanged — result compression is not implemented.
- There is no runtime enable/disable tool; `autoConnect` controls whether a
  server starts connected.
- Code mode requires a Deno executable and a restart to change modes. The
  sandbox exposes only servers that are already connected, so call `get_api`
  for `autoConnect: false` servers before `execute`.
- Sandbox resource use is bounded by the execution timeout and output cap, not
  by a hard memory limit.
- Sandboxed code cannot import modules; it reaches upstream tools only through
  `servers[...]`.

## Measuring token savings

`internal/gateway/tokenbench_test.go` estimates token spend with and without the
gateway using the `o200k_base` tokenizer and a synthetic catalog. It compares:

- **tool definitions** — what the client sees in its context on every request;
- **full flow** — input tokens for the whole task, counting two requests for a
  direct client (tool call, then answer) and five for the gateway
  (`search_servers`, `search_tools`, `get_tool_details`, `call_tool`, answer).

```bash
go test ./internal/gateway -run TestTokenSpendWithAndWithoutGateway -v
```

Example output (tokens, negative savings mean the gateway costs more):

| catalog | defs direct | defs gateway | defs saved | flow direct | flow gateway | flow saved |
|---|--:|--:|--:|--:|--:|--:|
| 1×1 | 84 | 866 | −931% | 298 | 5243 | −1659% |
| 1×4 | 423 | 866 | −105% | 976 | 5523 | −466% |
| 2×4 | 843 | 866 | −3% | 1816 | 5703 | −214% |
| 3×4 | 1263 | 866 | 31% | 2656 | 5839 | −120% |
| 5×8 | 4203 | 866 | 79% | 8536 | 5800 | 32% |
| 10×10 | 10511 | 866 | 92% | 21152 | 5855 | 72% |

The gateway pays a fixed discovery overhead. Definition tokens already drop at
around 12 tools, but the full flow only becomes cheaper once the catalog is
large: at 40 tools it saves about a third, and at 100 tools about 72%.

`TestCodeModeTokenTable` applies the same tokenizer to code mode. Its flow is
four requests regardless of how many upstream calls the script makes
(`search_servers`, `get_api`, `execute`, answer), and intermediate results stay
inside the script:

| catalog | calls | defs direct | defs code | flow direct | flow code | flow saved |
|---|--:|--:|--:|--:|--:|--:|
| 1×1 | 1 | 84 | 627 | 298 | 3371 | −1031% |
| 5×8 | 1 | 4203 | 627 | 8536 | 5563 | 35% |
| 5×8 | 3 | 4203 | 627 | 17480 | 5619 | 68% |
| 5×8 | 5 | 4203 | 627 | 26832 | 5675 | 79% |
| 10×10 | 3 | 10511 | 627 | 42712 | 6233 | 85% |
| 10×10 | 5 | 10511 | 627 | 64680 | 6291 | 90% |

Code mode has a lower fixed definition cost than discovery (627 vs 867 tokens
for three tools) but a much higher one than a tiny direct catalog (84 tokens),
so catalogs with a single tool still do not benefit. Its advantage grows with
chaining: the more calls a task needs, the more the direct and discovery flows
pay to round-trip intermediate results.

## Development

```bash
go test ./...          # unit and integration tests (spawns real stdio servers)
go test -race ./...
go vet ./...
```

Layout:

```
main.go                     CLI entry point
cmd/                        Cobra commands: serve, config, version
internal/config/            configuration parsing, validation, path resolution
internal/upstream/          MCP client connections (stdio, HTTP)
internal/gateway/           tool index, discovery tools, lazy connections
internal/codemode/          TypeScript generation and the Deno sandbox
```
