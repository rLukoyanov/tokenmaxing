# tokenmaxing

**An MCP proxy that turns upstream tools into a TypeScript API and runs your
agent's code in a sandbox.**

`tokenmaxing` sits between your MCP client and your MCP servers. It replaces a
large tool catalog with three tools and lets the model perform a whole chain of
calls in one script. Intermediate results never enter the conversation.

It speaks MCP over stdio, so it works with any client that can launch a local
MCP server: Claude Desktop, Claude Code, opencode, Cursor, Windsurf, MCP
Inspector, and others.

## Contents

- [What it is and why](#what-it-is-and-why)
- [How it works](#how-it-works)
- [Requirements](#requirements)
- [Install](#install)
- [Quick start](#quick-start)
- [Command examples](#command-examples)
- [Connection examples](#connection-examples)
- [Configuration](#configuration)
- [Tools](#tools)
- [Troubleshooting](#troubleshooting)
- [Security](#security)
- [Development](#development)

## What it is and why

MCP clients receive tool definitions on every request, and every tool result is
appended to the conversation and re-sent on the next turn. With a large catalog
or a multi-step task this is expensive even when the model uses only one or two
tools.

`tokenmaxing` changes the shape of the interaction:

| Direct MCP | tokenmaxing |
|---|---|
| Every tool definition, every request | Three definitions |
| One model turn per tool call | One script for the whole chain |
| Every intermediate result stays in context | Only `console` output returns |

The model works in three steps:

1. `search_servers` — find the server it needs.
2. `get_api` — read the TypeScript declarations for that server's tools.
3. `execute` — write async TypeScript that calls as many tools as it needs.

Because the script runs in one round trip, it can loop, branch, and call tools
in parallel without asking the model between steps.

Measured on four real servers (75 tools): tool definitions drop from **56,312**
to **666 tokens**. See [docs/real-benchmark.md](docs/real-benchmark.md).

The trade-off is a fixed setup cost: three tool definitions and one `get_api`
response per server. Tiny catalogs can be cheaper without the proxy. Large
catalogs and multi-call tasks win clearly.

## How it works

```
MCP client
    │ stdio
    ▼
┌──────────────────────────────────────────────┐
│ tokenmaxing                                  │
│                                              │
│  search_servers → get_api → execute          │
│                              │               │
│                              ▼               │
│                     Deno sandbox             │
│      (no filesystem; network only to HTTP    │
│       MCP hosts)                             │
└──────────────────────────────┬───────────────┘
                               │  await servers[server][tool](args)
                               ▼
                 upstream MCP servers
                 (stdio command or HTTP url)
```

A typical flow:

```text
search_servers {"query":"github"}
  → github (connected=false)

get_api {"servers":["github"]}
  → TypeScript declarations for the GitHub tools

execute {"code":"const r = await servers.github.search_repositories({query:\"mcp language:go\", perPage: 3}); console.log(r.text);"}
  → only the console output
```

`get_api` and `execute` are separate on purpose: the model reads the exact
signatures once, then writes a script that makes every call it needs.

The sandbox is a fresh Deno process per `execute` call. Filesystem access,
environment access, subprocesses, OS information, and FFI are denied. Network
access is limited to the `host:port` pairs of configured HTTP upstreams;
stdio-only setups get no sockets at all. Upstream credentials stay in the proxy
and are never visible to the script.

The trade-off: Deno startup adds a few tens of milliseconds to tiny local tasks,
and wins on network-bound chains because the script can use `Promise.all`.

## Requirements

- **Go 1.25.8+** to build from source.
- **Deno 2.x** — required. Every `execute` call runs in a Deno process.
- **Node.js 24+ / npx** only if an upstream you configure is an npm package.

macOS, Linux, and Windows are supported. Use absolute paths in client configs:
GUI clients often run with a minimal `PATH`.

## Install

```bash
git clone https://github.com/rLukoyanov/tokenmaxing.git
cd tokenmaxing
./install.sh
```

`install.sh` builds the binary, installs it to `~/.local/bin/tokenmaxing`, and
adds that directory to your shell profile (zsh, bash, or fish) if it is not
already on `PATH`. It also warns when Deno is missing.

| Flag | Description |
|---|---|
| `--prefix DIR` | Install somewhere else. |
| `--no-path` | Do not modify the shell profile. |
| `-h`, `--help` | Show help. |

If the script is not executable, run `sh install.sh`. It requires a POSIX shell
(macOS/Linux); on Windows, build manually. Restart the shell after installation.

Build manually instead:

```bash
go build -o tokenmaxing .
```

Then move `tokenmaxing` to a directory on `PATH`.

Install Deno:

```bash
# macOS
brew install deno

# Linux / macOS
curl -fsSL https://deno.land/install.sh | sh

# Windows (PowerShell)
irm https://deno.land/install.ps1 | iex
```

Verify both:

```bash
tokenmaxing version
deno --version
```

## Quick start

If you already have MCP servers configured in Claude Desktop, Claude Code,
opencode, Cursor, or Windsurf, skip the manual setup:

```bash
tokenmaxing adopt --dry-run   # preview the plan
tokenmaxing adopt             # import servers and rewire the client
```

`adopt` copies the existing servers into the tokenmaxing config, replaces the
client's MCP section with a `tokenmaxing` entry, and saves the original as
`<file>.bak`. Restart the client, then continue with step 4. Details:
[Command examples → adopt](#tokenmaxing-adopt).

Otherwise, follow steps 1–3 for a fresh setup.

### 1. Create a workspace and a config

```bash
mkdir -p "$HOME/tokenmaxing-demo"
printf 'hello from tokenmaxing\n' > "$HOME/tokenmaxing-demo/hello.txt"
```

Create `/absolute/path/tokenmaxing.json`:

```json
{
  "mcpServers": {
    "filesystem": {
      "command": "npx",
      "args": [
        "-y",
        "@modelcontextprotocol/server-filesystem",
        "/absolute/path/to/tokenmaxing-demo"
      ],
      "description": "Read and write files in my demo directory"
    }
  }
}
```

Replace `/absolute/path/...` with real absolute paths.

### 2. Validate it

```bash
tokenmaxing config validate --config /absolute/path/tokenmaxing.json
```

```text
/absolute/path/tokenmaxing.json: ok, 1 MCP server(s) configured, deno=deno
```

### 3. Connect your client

Use one of the snippets in [Connection examples](#connection-examples). For
example, Claude Code:

```bash
claude mcp add tokenmaxing -- \
  /absolute/path/tokenmaxing serve --config /absolute/path/tokenmaxing.json
```

Restart the client.

### 4. Use it

Ask:

> List the files in my demo directory and read `hello.txt`.

The model should call `search_servers` → `get_api` → `execute`, and the answer
should contain the file contents.

## Command examples

### `tokenmaxing version`

```bash
tokenmaxing version
```

```text
tokenmaxing dev (commit none, built unknown, go1.25.8)
```

### `tokenmaxing config validate`

Check the config without connecting to anything:

```bash
tokenmaxing config validate --config /absolute/path/tokenmaxing.json
```

```text
/absolute/path/tokenmaxing.json: ok, 2 MCP server(s) configured, deno=deno
```

A missing Deno binary produces a warning on stderr but does not fail the
command. An invalid server or URL exits with code `1`.

### `tokenmaxing serve`

Start the proxy over stdio. This is what a client launches:

```bash
tokenmaxing serve \
  --config /absolute/path/tokenmaxing.json \
  --deno /absolute/path/to/deno
```

Logs go to stderr; stdout is reserved for MCP. Example:

```text
level=INFO msg="connected upstream server" server=filesystem tools=10
level=INFO msg="tokenmaxing gateway ready" config=/... configured=1 connected=1 deno=deno
```

`serve` exits non-zero when no `autoConnect` upstream connects or Deno cannot
be found. It runs until its stdin closes or it receives `SIGINT`/`SIGTERM`.

### `tokenmaxing adopt`

Move existing MCP servers from other clients behind the proxy:

```bash
# Preview everything that will change
tokenmaxing adopt --dry-run

# Adopt every detected client
tokenmaxing adopt

# Adopt specific clients
tokenmaxing adopt claude-desktop opencode
```

For each client, `adopt`:

1. copies its MCP server entries into the tokenmaxing config;
2. replaces its MCP section with one `tokenmaxing` entry;
3. saves the original as `<file>.bak`.

Supported clients: `claude-desktop`, `claude-code`, `opencode`, `cursor`, and
`windsurf`. Without arguments, every supported client with an existing config
is considered.

Example output:

```text
tokenmaxing config: /path/config.json
  + filesystem (Claude Desktop)
  + memory (opencode)
  wrote 2 server(s)

client entry: /path/tokenmaxing serve --config /path/config.json

Claude Desktop: /path/claude_desktop_config.json
  imported filesystem
  backed up to /path/claude_desktop_config.json.bak
  now launches tokenmaxing
```

Notes:

| Flag | Default | Description |
|---|---|---|
| `--dry-run` | `false` | Show the plan without writing. |
| `--binary PATH` | running binary or `tokenmaxing` on `PATH` | Binary to write into client configs. |
| `--config PATH` | `TOKENMAXING_CONFIG` or user config dir | Config to merge into. |

- Existing servers win on a name conflict; the report shows what was ignored.
- Only the MCP section is replaced. Other settings and comments are preserved.
- Disabled opencode servers are not imported.
- A client file with an unreadable server entry is left untouched.
- Close the client before adoption and restart it afterwards.
- Claude Code local-scope servers (`projects.<cwd>.mcpServers`) are not
  migrated; re-add them with `claude mcp add -s user ...`.
- Secrets are copied into the tokenmaxing config, which is written with mode
  `0600`.

Full discovery rules, defaults, and output: [docs/cli.md](docs/cli.md#tokenmaxing-adopt).

## Connection examples

Replace `/absolute/path/...` with real absolute paths. Any local stdio client
can launch:

```bash
/absolute/path/tokenmaxing serve --config /absolute/path/tokenmaxing.json
```

### Claude Desktop

Add to `claude_desktop_config.json` and restart:

```json
{
  "mcpServers": {
    "tokenmaxing": {
      "command": "/absolute/path/tokenmaxing",
      "args": ["serve", "--config", "/absolute/path/tokenmaxing.json"]
    }
  }
}
```

Config locations: `~/Library/Application Support/Claude/` (macOS),
`%APPDATA%\Claude\` (Windows), `~/.config/Claude/` (Linux).

### Claude Code

```bash
claude mcp add tokenmaxing -- \
  /absolute/path/tokenmaxing serve --config /absolute/path/tokenmaxing.json
```

Add `-s user` to use it in all projects. Verify with `claude mcp list`.

### opencode

Project `opencode.json`/`opencode.jsonc` or global
`~/.config/opencode/opencode.json`/`.jsonc`:

```json
{
  "mcp": {
    "tokenmaxing": {
      "type": "local",
      "command": [
        "/absolute/path/tokenmaxing",
        "serve",
        "--config",
        "/absolute/path/tokenmaxing.json"
      ],
      "enabled": true
    }
  }
}
```

Restart opencode and run `opencode mcp list`.

### Cursor, Windsurf, Zed, and others

Use the same command/args pair. Cursor reads `~/.cursor/mcp.json` or
`.cursor/mcp.json`; Windsurf reads `~/.codeium/windsurf/mcp_config.json`. For
debugging without an agent, use MCP Inspector:

```bash
npx @modelcontextprotocol/inspector \
  /absolute/path/tokenmaxing serve --config /absolute/path/tokenmaxing.json
```

## Configuration

The config is JSON and compatible with Claude Desktop's `mcpServers` format.
Unknown fields are ignored.

```json
{
  "denoPath": "deno",
  "mcpServers": {
    "filesystem": {
      "command": "npx",
      "args": ["-y", "@modelcontextprotocol/server-filesystem", "/tmp"],
      "env": { "LOG_LEVEL": "warn" },
      "description": "Local filesystem access"
    },
    "github": {
      "url": "https://api.githubcopilot.com/mcp/",
      "headers": { "Authorization": "Bearer YOUR_TOKEN" },
      "description": "GitHub repositories, issues, and pull requests",
      "autoConnect": false
    }
  }
}
```

Top-level fields:

| Field | Default | Description |
|---|---|---|
| `denoPath` | `"deno"` | Deno executable. Use an absolute path for GUI clients. |
| `mcpServers` | `{}` | Map of upstream server name → connection settings. |

Per-server fields:

| Field | Transport | Description |
|---|---|---|
| `command` | stdio | Executable that starts the upstream server. |
| `args` | stdio | Arguments passed to `command`. |
| `env` | stdio | Extra environment variables. |
| `url` | HTTP | Remote MCP endpoint (`http` or `https`). |
| `headers` | HTTP | Headers added to every request. |
| `description` | both | Summary used by `search_servers`. Write it well. |
| `autoConnect` | both | Connect at startup. Defaults to `true`. |

Set exactly one of `command` or `url`.

`autoConnect: false` keeps a server disconnected until the model names it in
`get_api` or a script calls it. At least one upstream must connect at startup,
so keep your main server on `autoConnect: true`.

The file is resolved from:

1. `--config <path>`
2. `TOKENMAXING_CONFIG`
3. `<user config dir>/tokenmaxing/config.json`

`env` and `headers` are stored in plain text. Keep the file at `chmod 600` and
out of version control, or inject secrets through a wrapper script.

## Tools

### `search_servers`

Find a server by name or description. An empty query lists all.

```json
{ "query": "filesystem", "limit": 5 }
```

Returns `name`, `description`, `transport`, `autoConnect`, `connected`,
`toolCount`, and `error` when a connection failed.

### `get_api`

Return TypeScript declarations for one or more servers. This also connects
`autoConnect: false` servers.

```json
{ "servers": ["filesystem"] }
```

```ts
declare const servers: {
  filesystem: {
    /** Read a complete file as text */
    read_text_file(input: { path: string }): Promise<R>;
  };
};
```

By default descriptions are brief. Pass `"detail": "full"` when the upstream
prose matters, and filter by exact tool name when you know it:

```json
{ "servers": ["github"], "tools": ["issue_read"], "detail": "full" }
```

The output is capped at 256 KiB. Request only the servers you need.

### `execute`

Run async TypeScript in a fresh Deno process:

```json
{
  "code": "const r = await servers.filesystem.read_text_file({ path: \"/tmp/notes.txt\" });\nconsole.log(r.text);",
  "timeoutMs": 30000
}
```

A multi-call example that reads several files and prints only a summary:

```ts
const list = await servers.filesystem.list_directory({ path: "/tmp/docs" });
const names = JSON.parse(list.text)
  .filter((entry: any) => entry.name.endsWith(".md"))
  .map((entry: any) => entry.name);

const docs = await Promise.all(
  names.map((name: string) =>
    servers.filesystem.read_text_file({ path: `/tmp/docs/${name}` }),
  ),
);

console.log(`${names.length} files, ${docs.reduce((n, d) => n + d.text.length, 0)} chars`);
```

- Tools return Promises; `Promise.all` works.
- Results have the shape `{ text, structuredContent?, isError?, content? }`.
- Only `console.log/info/warn/error/debug` output is returned.
- `import`, `export`, `require`, `Deno.*`, `eval`, and `Function` are
  unavailable.
- `timeoutMs` defaults to 30000 and is clamped to 120000. Each run has a
  100-call limit.

## Troubleshooting

| Symptom | Fix |
|---|---|
| `no upstream MCP servers could be connected` | Keep at least one server on `autoConnect: true`; check its command/url and environment. |
| `deno executable not found` | Install Deno or pass `--deno /absolute/path/to/deno`. |
| Client does not list `tokenmaxing` | Use absolute paths, restart the client, and check `claude mcp list` / `opencode mcp list`. |
| `spawn npx ENOENT` in a GUI client | Use absolute paths to `npx`/`node`, or a server binary. |
| `servers.<name> is undefined` in `execute` | Call `get_api` for that server first (it was `autoConnect: false`). |
| `get_api` says the API is too large | Request fewer servers or filter with `tools`. |
| `execution timed out` | Raise `timeoutMs` (max 120000) or fetch less data. |
| Tools changed upstream | Restart `tokenmaxing`; tool lists are cached per connection. |

Use `-v` for debug logs.

## Security

- **Credentials stay in the proxy.** Upstream headers and env are not exposed
  to sandboxed scripts.
- **The sandbox has no host access.** No filesystem, environment, subprocesses,
  or FFI. Network is limited to configured HTTP MCP hosts.
- **`execute` inherits upstream authority.** A script can call any connected
  tool, including destructive ones. Use upstream read-only modes and
  `autoConnect: false` to limit scope.
- **Config files can contain secrets.** Use `chmod 600` and keep them out of
  git.
- **Trust boundary.** Upstream commands run with your user privileges, and the
  sandbox trusts the local `deno` binary. Pin absolute paths in shared
  environments.

Known limits: no hard memory cap (only a timeout), no direct tool calls, no
built-in OAuth flow, and sandboxed code cannot import modules.

## Development

```bash
go test ./...          # unit + integration tests (spawns real stdio servers)
go test -race ./...
go vet ./...
```

Deno tests skip automatically when `deno` is missing. The real-server benchmark
is opt-in:

```bash
TOKENMAXING_REAL_BENCH=1 \
  go test ./internal/gateway -run TestRealServerBenchmark -v -timeout 10m
```

Layout:

```
main.go                 CLI entry point
install.sh              build, install, and add the binary to PATH
cmd/                    Cobra commands: serve, adopt, config, version
internal/config/        config parsing, validation, path resolution
internal/upstream/      MCP client connections (stdio, HTTP)
internal/gateway/       search_servers, get_api, execute
internal/codemode/      JSON Schema → TypeScript, Deno sandbox and bridge
internal/harness/       migration of other clients' configs
docs/                   benchmark report and CLI reference
```

## Links

- [Model Context Protocol](https://modelcontextprotocol.io)
- [MCP Go SDK](https://github.com/modelcontextprotocol/go-sdk)
- [Deno](https://deno.com)
- [Cloudflare: Code Mode](https://blog.cloudflare.com/code-mode/)
- [Reference MCP servers](https://github.com/modelcontextprotocol/servers)
- [Full CLI reference](docs/cli.md)
