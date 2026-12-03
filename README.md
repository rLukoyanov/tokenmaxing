# tokenmaxing

**An MCP proxy that turns upstream tools into a TypeScript API and runs your
agent's code in a sandbox.**

`tokenmaxing` sits between your MCP client and your MCP servers. Instead of
sending every upstream tool definition on every request — and re-sending every
intermediate tool result on every turn — it exposes three tools:

- `search_servers` — find an upstream server.
- `get_api` — read the TypeScript declarations for that server's tools.
- `execute` — run async TypeScript in a disposable Deno sandbox.

The script can call as many upstream tools as it needs. Intermediate results
never enter the model's context; only what the script writes to `console` is
returned. This follows Cloudflare's
[Code Mode](https://blog.cloudflare.com/code-mode/) approach: models write code
against typed APIs better than they emit one tool call per turn.

It speaks MCP over stdio, so it works with any client that can launch a local
MCP server: Claude Desktop, Claude Code, opencode, MCP Inspector, and others.

## Contents

- [Why tokenmaxing](#why-tokenmaxing)
- [How it works](#how-it-works)
- [Requirements](#requirements)
- [Install](#install)
- [Quick start](#quick-start)
- [Configuration](#configuration)
- [Connect your client](#connect-your-client)
- [Tools](#tools)
- [Examples](#examples)
- [CLI reference](#cli-reference)
- [Troubleshooting](#troubleshooting)
- [Security and privacy](#security-and-privacy)
- [Benchmarks](#benchmarks)
- [Limitations](#limitations)
- [Development](#development)
- [FAQ](#faq)

## Why tokenmaxing

Tool definitions are part of every request. A large catalog is expensive even
when the model uses one tool. These numbers come from the project's synthetic
benchmark (see [Benchmarks](#benchmarks)); real catalogs vary with how verbose
their descriptions and schemas are:

| Catalog | Tool definitions |
|---|--:|
| 10 tools | ~1k tokens |
| 40 tools | ~4.2k tokens |
| 100 tools | ~10.5k tokens |

The 10-tool row is interpolated between the measured 8-tool (843) and 12-tool
(1,263) cases. The 40- and 100-tool rows are measured directly.

Real servers can be much heavier. A separate benchmark with four real servers —
filesystem, memory, everything, and GitHub — measured **75 tools and 56,312
definition tokens**. Code mode replaced that with 666 tokens. See the
[real-server benchmark](docs/real-benchmark.md).

Multi-step tasks are worse. In a direct setup, every tool result is appended to
the conversation and re-sent on the next turn. `tokenmaxing` attacks both costs:

- **Three definitions**, not the catalog.
- **One round trip for a whole chain**: a script loops, branches, and calls
  tools in parallel without asking the model between steps.
- **Smaller context**: intermediate results stay inside the sandbox.

The trade-off is a fixed setup cost. On tiny catalogs a direct setup can be
cheaper; on large catalogs and multi-call tasks the proxy wins clearly. See
[Benchmarks](#benchmarks).

## How it works

```
MCP client (Claude Desktop, Claude Code, opencode, ...)
        │  stdio
        ▼
┌──────────────────────────────────────────────┐
│ tokenmaxing                                  │
│                                              │
│  search_servers → get_api → execute          │
│                              │               │
│                              ▼               │
│                     Deno sandbox             │
│      (network only to HTTP MCP hosts, no fs) │
└──────────────────────────────┬───────────────┘
                               │  await servers[server][tool](args)
                               ▼
                 upstream MCP servers
                 (stdio command or HTTP url)
```

The sandbox reaches MCP servers through the `servers` bridge, which is the only
route for stdio upstreams and carries their credentials. If you configure HTTP
upstreams, the sandbox also gets host-scoped network access to exactly those
`host:port` pairs. API tokens and headers stay in the proxy process; the script
sees only results.

## Requirements

- **Go 1.25.8+** to build from source. This repository does not publish release
  binaries yet.
- **Deno 2.x** — required. `tokenmaxing` runs every script in a Deno process.
- **Node.js 24+ / npx** only if an upstream you configure is an npm package,
  such as the filesystem server used in the quick start. The current filesystem
  server declares `"node": ">=24"`.
- macOS, Linux, or Windows. The test suite is exercised on macOS; stdio and
  Deno are cross-platform, but Windows users should prefer absolute paths and
  `npx.cmd`.

## Install

Build from source and put the binary somewhere stable:

```bash
git clone https://github.com/rLukoyanov/tokenmaxing.git
cd tokenmaxing
go build -o tokenmaxing .
```

```bash
# optional: make it available on PATH
mkdir -p "$HOME/.local/bin"
mv tokenmaxing "$HOME/.local/bin/"
export PATH="$HOME/.local/bin:$PATH"
```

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

> Use **absolute paths** for the binary, the config file, and Deno in client
> configurations. GUI-launched clients often have a minimal `PATH`.

> **Upgrading from an earlier version?** The discovery mode and the
> `--code-mode` flag are gone; `serve` always runs code mode. Old configs still
> load because unknown fields are ignored, but a command containing
> `--code-mode` must drop that flag.

## Quick start

### 1. Create a workspace and a proxy config

```bash
mkdir -p "$HOME/tokenmaxing-demo"
printf 'hello from tokenmaxing\n' > "$HOME/tokenmaxing-demo/hello.txt"
```

Create `tokenmaxing.json`:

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

Replace `/absolute/path/to/tokenmaxing-demo` with the absolute path you created
(for example `/Users/you/tokenmaxing-demo` or `/home/you/tokenmaxing-demo`).

> `tokenmaxing.json` describes **upstream** servers. Your MCP client's config
> will point at `tokenmaxing` itself — see step 4.

### 2. Validate and smoke-test

```bash
tokenmaxing config validate --config ./tokenmaxing.json
# tokenmaxing.json: ok, 1 MCP server(s) configured, deno=deno
```

Start it manually once:

```bash
tokenmaxing serve --config ./tokenmaxing.json -v
```

You should see the upstream connect and `deno=...` in the ready line. The
process speaks MCP on stdout; stop it with `Ctrl+C`. If it exits with
`no upstream MCP servers could be connected` or `deno executable not found`,
see [Troubleshooting](#troubleshooting).

### 3. Add it to your client

Claude Desktop, Claude Code, and opencode examples are in
[Connect your client](#connect-your-client). Use absolute paths:

```json
{
  "mcpServers": {
    "tokenmaxing": {
      "command": "/absolute/path/to/tokenmaxing",
      "args": ["serve", "--config", "/absolute/path/to/tokenmaxing.json"]
    }
  }
}
```

### 4. Use it

Restart the client and ask:

> List the files in my demo directory and read `hello.txt`.

The model should call `search_servers` → `get_api` → `execute`, and the answer
should contain the file contents.

## Configuration

`tokenmaxing` is configured with a JSON file. It is compatible with Claude
Desktop's `mcpServers` format, so existing server blocks can be reused. Unknown
fields are ignored.

```json
{
  "denoPath": "deno",
  "mcpServers": {
    "filesystem": {
      "command": "npx",
      "args": ["-y", "@modelcontextprotocol/server-filesystem", "/tmp"],
      "env": { "LOG_LEVEL": "warn" },
      "description": "Local filesystem access",
      "autoConnect": true
    },
    "remote-example": {
      "url": "https://example.com/mcp",
      "headers": { "Authorization": "Bearer YOUR_TOKEN" },
      "description": "A remote MCP server",
      "autoConnect": false
    }
  }
}
```

### Top-level fields

| Field | Default | Description |
|---|---|---|
| `denoPath` | `"deno"` | Deno executable used by `execute`. Use an absolute path for GUI clients. |
| `mcpServers` | `{}` | Map of upstream server name → connection settings. |

### Per-server fields

| Field | Transport | Description |
|---|---|---|
| `command` | stdio | Executable that starts the upstream MCP server. |
| `args` | stdio | Arguments passed to `command`. |
| `env` | stdio | Extra environment variables for the child process. |
| `url` | HTTP | Remote MCP endpoint (`http` or `https`). |
| `headers` | HTTP | Headers added to every request, e.g. `Authorization`. |
| `description` | both | Human-readable summary used by `search_servers`. Write it well — it is how the model finds the server. |
| `autoConnect` | both | Connect at startup. Defaults to `true`. |

Exactly one of `command` or `url` must be set per server. Server names are JSON
object keys, so they must be unique and non-empty.

### Config path resolution

The file is looked up in this order:

1. `--config <path>`
2. `TOKENMAXING_CONFIG` environment variable
3. `<user config dir>/tokenmaxing/config.json`
   - macOS: `~/Library/Application Support/tokenmaxing/config.json`
   - Linux: `~/.config/tokenmaxing/config.json`
   - Windows: `%AppData%\tokenmaxing\config.json`

### `autoConnect`

- `true` or omitted: connect at startup and index tools immediately.
- `false`: do not connect at startup. The server still appears in
  `search_servers` with `connected: false`. It connects when the model names it
  in `get_api` or when a sandboxed call needs it.

> **At least one upstream must connect at startup.** `serve` exits with
> `no upstream MCP servers could be connected` when every `autoConnect` server
> fails, or when all servers are `autoConnect: false`. Keep the server you use
> most on `autoConnect: true`.

> **Lazy servers need `get_api` first.** A server with `autoConnect: false` is
> not in the `execute` manifest until `get_api` connects it. After that,
> `servers["name"][...]` works.

### Secrets

Remote `headers` and stdio `env` values are stored in plain text in the config
file. Keep the file private (`chmod 600`), do not commit it, and prefer a
wrapper script that injects tokens from your environment or credential store.
See the [GitHub example](#github).

## Connect your client

Any client that supports local stdio MCP servers can launch:

```bash
/absolute/path/to/tokenmaxing serve --config /absolute/path/to/tokenmaxing.json
```

### Claude Desktop

Config file:

- macOS: `~/Library/Application Support/Claude/claude_desktop_config.json`
- Windows: `%APPDATA%\Claude\claude_desktop_config.json`
- Linux: `~/.config/Claude/claude_desktop_config.json`

```json
{
  "mcpServers": {
    "tokenmaxing": {
      "command": "/absolute/path/to/tokenmaxing",
      "args": [
        "serve",
        "--config",
        "/absolute/path/to/tokenmaxing.json"
      ]
    }
  }
}
```

Restart Claude Desktop. The proxy appears as an MCP server named `tokenmaxing`.

Remote MCP servers in Claude Desktop are added through **Settings → Connectors
→ Add custom connector**, not through this JSON file. `tokenmaxing` is a local
stdio server, so use the snippet above.

If something fails, Claude Desktop writes per-server logs to
`~/Library/Logs/Claude/mcp-server-*.log` on macOS and
`%APPDATA%\Claude\logs\` on Windows.

### Claude Code

```bash
claude mcp add tokenmaxing -- \
  /absolute/path/to/tokenmaxing serve --config /absolute/path/to/tokenmaxing.json
```

```bash
claude mcp list
claude mcp get tokenmaxing
claude mcp remove tokenmaxing
```

Add `-s user` (or `--scope user`) before the name to use the server in all
projects, or `-s project` to share it through the repository:

```bash
claude mcp add -s user tokenmaxing -- \
  /absolute/path/to/tokenmaxing serve --config /absolute/path/to/tokenmaxing.json
```

For complex setups, `claude mcp add-json` accepts a JSON object:

```bash
claude mcp add-json tokenmaxing \
  '{"type":"stdio","command":"/absolute/path/to/tokenmaxing","args":["serve","--config","/absolute/path/to/tokenmaxing.json"]}'
```

### opencode

Project config (`opencode.json`, `opencode.jsonc`, or
`.opencode/opencode.json`) or global config (`~/.config/opencode/opencode.json`
or `.jsonc`):

```jsonc
{
  "$schema": "https://opencode.ai/config.json",
  "mcp": {
    "tokenmaxing": {
      "type": "local",
      "command": [
        "/absolute/path/to/tokenmaxing",
        "serve",
        "--config",
        "/absolute/path/to/tokenmaxing.json"
      ],
      "enabled": true,
      "timeout": 120000
    }
  }
}
```

Restart opencode after changing the config, then verify:

```bash
opencode mcp list
```

`opencode mcp add` is interactive; editing the JSON config is the most
predictable way to set a local command with several arguments. In header
values, opencode supports `{env:VAR}` and `{file:path}` interpolation — use
`{env:GITHUB_PERSONAL_ACCESS_TOKEN}`, not shell-style `${VAR}`, which is not
substituted.

### MCP Inspector

To debug the proxy without an agent:

```bash
npx @modelcontextprotocol/inspector \
  /absolute/path/to/tokenmaxing serve --config /absolute/path/to/tokenmaxing.json
```

Inspect the tool list, call `search_servers`, `get_api`, and `execute`.

### Any other stdio client

Use the same command/args pair. If the client supports remote HTTP MCP servers,
it still needs to launch this proxy locally; `tokenmaxing` itself is a stdio
server.

## Tools

The client sees three tools.

### `search_servers`

Find an upstream server by name or description.

```json
{ "query": "filesystem", "limit": 5 }
```

Returns compact summaries: `name`, `description`, `transport`, `autoConnect`,
`connected`, `toolCount`, and `error` when a connection failed. An empty query
lists all servers.

Start here when you do not know which server provides a capability. If you
already know the server name, skip to `get_api`.

### `get_api`

Return TypeScript declarations for one or more upstream servers. This connects
`autoConnect: false` servers on demand.

```json
{ "servers": ["filesystem"] }
```

Omitting `servers` describes every connected server. `tools` filters by exact
name:

```json
{ "servers": ["github"], "tools": ["search_repositories", "get_file_contents"] }
```

The result is compact TypeScript with inlined types:

```ts
type R = { text: string; structuredContent?: unknown; isError?: boolean; content?: unknown[] };
declare const servers: {
  filesystem: {
    /** Read a complete file as text */
    read_text_file(input: { path: string }): Promise<R>;
  };
};
```

By default `get_api` uses **brief docs**: the first ~120 characters of each tool
description and a ~40-character hint per property. This keeps the response
small. Pass `detail: "full"` when the upstream prose matters:

```json
{ "servers": ["github"], "tools": ["issue_read"], "detail": "full" }
```

Non-identifier server or tool names are declared as quoted properties and are
called with bracket notation: `servers["my-server"]["read-file"]({...})`.

The output is capped at 256 KiB. Request only the servers you need, filter with
`tools`, and prefer the default brief docs.

### `execute`

Run async TypeScript in a fresh Deno process:

```json
{
  "code": "const r = await servers.filesystem.read_text_file({ path: \"/tmp/notes.txt\" });\nconsole.log(r.text);",
  "timeoutMs": 30000
}
```

- Tools return Promises; `Promise.all` works and calls run in parallel.
- Results have the shape `{ text, structuredContent?, isError?, content? }`;
  `text` joins all text blocks.
- Only `console.log/info/warn/error/debug` output is returned. The value of
  `return` and the final expression are not returned.
- TypeScript type annotations are stripped by Deno. `import`, `export`,
  `require`, `Deno.*`, `eval`, and `Function` are unavailable.
- `timeoutMs` defaults to 30000 and is clamped to 120000. Each run has a
  100-call limit.
- The tool result is marked as an error when the script throws, the deadline
  passes, or the sandbox cannot start.

### Typical flow

```
search_servers   {"query": "github"}
  → github (connected=false)

get_api          {"servers": ["github"]}
  → TypeScript declarations

execute          {"code": "const r = await servers.github.search_repositories({query:\"mcp language:go\", perPage: 3});\nconsole.log(r.text);"}
  → console output
```

`get_api` and `execute` are deliberately separate: the model reads the exact
signatures once, then writes a script that makes every call it needs.

### Sandbox guarantees

Each `execute` call gets a new Deno process with explicit denies for filesystem
reads and writes, environment access, subprocesses, OS information, and FFI:
`--deny-read`, `--deny-write`, `--deny-env`, `--deny-run`, `--deny-sys`,
`--deny-ffi`.

Network access is **host-scoped**:

- If the config contains HTTP upstreams, Deno receives
  `--allow-net=host:port,...` derived from those URLs (the scheme's default port
  is used when the URL omits it). Only those exact host/port pairs are
  reachable; no wildcard, no other hosts.
- If every upstream is stdio, the sandbox gets `--deny-net` and has no sockets
  at all.
- stdio upstreams are always reached through the `servers` bridge. HTTP
  upstreams are reached through the bridge too; the allowlist exists for scripts
  that need to talk to the same HTTP host directly.
- The allowlist is host-level, not path-level: a script can `fetch` any path on
  an allowed host. It does not receive the proxy's upstream headers, so direct
  requests are unauthenticated unless the host is public.
- `localhost` is allowed only when an HTTP upstream points at `localhost`; no
  other local port is reachable.

The `servers` bridge is the only route to stdio upstreams and the only route
that carries upstream credentials. The `Deno` global is hidden, `eval`/`Function`
are disabled, the wire protocol uses marker-prefixed JSON lines, and the script
lives in a `0700` temporary directory that is removed after the run.

Residual risks: CPU is bounded by the timeout, not memory; and the sandbox
trusts the local `deno` binary (pin it with `denoPath`).

## Examples

### Filesystem

Upstream: [`@modelcontextprotocol/server-filesystem`](https://github.com/modelcontextprotocol/servers/tree/main/src/filesystem).

```json
{
  "mcpServers": {
    "filesystem": {
      "command": "npx",
      "args": [
        "-y",
        "@modelcontextprotocol/server-filesystem",
        "/absolute/path/allowed/directory"
      ],
      "description": "Read, write and list files under the allowed directory"
    }
  }
}
```

First launch may take a few seconds while `npx` downloads the package. Pre-run
it once if your client has a short MCP startup timeout:

```bash
npx -y @modelcontextprotocol/server-filesystem /absolute/path/allowed/directory </dev/null
```

(The server exits immediately on closed stdin; this only warms the `npx`
cache.)

Tool names include `read_text_file`, `read_multiple_files`, `write_file`,
`list_directory`, `directory_tree`, `search_files`, and `get_file_info`.
(`read_file` still exists as a deprecated alias.) Add `--read-only` to the npx
arguments to hide the write tools.

A script that reads several files and returns only a summary:

```ts
const list = await servers.filesystem.list_directory({
  path: "/absolute/path/allowed/directory",
});
const names = JSON.parse(list.text)
  .filter((entry: any) => entry.name.endsWith(".md"))
  .map((entry: any) => entry.name);

const docs = await Promise.all(
  names.map((name: string) =>
    servers.filesystem.read_text_file({
      path: `/absolute/path/allowed/directory/${name}`,
    }),
  ),
);

console.log(`${names.length} files, ${docs.reduce((n, d) => n + d.text.length, 0)} chars`);
```

### GitHub

Upstream:
[`github/github-mcp-server`](https://github.com/github/github-mcp-server).
GitHub documents four installation methods; pick one:

```bash
# Docker (stdio; forwards the token from your environment)
docker run -i --rm -e GITHUB_PERSONAL_ACCESS_TOKEN \
  ghcr.io/github/github-mcp-server
```

```bash
# Build from source
git clone https://github.com/github/github-mcp-server.git
cd github-mcp-server
go build -o "$HOME/.local/bin/github-mcp-server" ./cmd/github-mcp-server
```

You can also download a release binary from the project's Releases page. The
binary must be run as `github-mcp-server stdio`.

`go install` also works, though it is not listed in GitHub's documentation:

```bash
GOBIN="$HOME/.local/bin" \
  go install github.com/github/github-mcp-server/cmd/github-mcp-server@latest
```

> The GitHub server currently requires Go 1.26.8+, newer than `tokenmaxing`.
> With `GOTOOLCHAIN=auto` (the default) Go downloads the needed toolchain
> automatically.

Create a wrapper so the token never lands in JSON. Save as
`$HOME/.local/bin/tokenmaxing-github-mcp` and `chmod +x`:

```sh
#!/bin/sh
set -eu

TOKEN="${GITHUB_PERSONAL_ACCESS_TOKEN:-${GH_TOKEN:-${GITHUB_TOKEN:-}}}"
if [ -z "$TOKEN" ] && command -v gh >/dev/null 2>&1; then
  TOKEN="$(gh auth token 2>/dev/null || true)"
fi
if [ -z "$TOKEN" ]; then
  echo "GitHub MCP needs auth; run 'gh auth login' or set GITHUB_PERSONAL_ACCESS_TOKEN" >&2
  exit 1
fi

export GITHUB_PERSONAL_ACCESS_TOKEN="$TOKEN"
exec "$HOME/.local/bin/github-mcp-server" stdio "$@"
```

Authenticate once:

```bash
gh auth login          # or export GITHUB_PERSONAL_ACCESS_TOKEN=...
gh auth status
```

Add the upstream:

```json
{
  "mcpServers": {
    "github": {
      "command": "/absolute/path/to/tokenmaxing-github-mcp",
      "args": ["--toolsets", "default", "--read-only"],
      "description": "GitHub repositories, issues, pull requests, users and code search",
      "autoConnect": false
    }
  }
}
```

`--read-only` prevents writes from a sandboxed script. Remove it to allow
issues/PRs; choose toolsets with `--toolsets repos,issues,pull_requests`.
The default toolset exposes around 27 tools.

Prefer the remote server? It is an HTTP MCP endpoint:

```json
{
  "mcpServers": {
    "github": {
      "url": "https://api.githubcopilot.com/mcp/",
      "headers": { "Authorization": "Bearer YOUR_TOKEN" },
      "description": "GitHub (remote MCP)",
      "autoConnect": false
    }
  }
}
```

`tokenmaxing` sends headers literally; there is no environment expansion. Keep
the file at `chmod 600` and out of version control, or use the wrapper above.

### Remote HTTP upstream

Any streamable-HTTP MCP server works:

```json
{
  "mcpServers": {
    "remote": {
      "url": "https://example.com/mcp",
      "headers": {
        "Authorization": "Bearer YOUR_TOKEN",
        "X-API-Key": "YOUR_KEY"
      },
      "description": "Remote MCP server",
      "autoConnect": false
    }
  }
}
```

## CLI reference

```text
tokenmaxing serve [--config PATH] [--deno PATH] [-v]
tokenmaxing config validate [--config PATH]
tokenmaxing version
```

| Flag | Scope | Description |
|---|---|---|
| `--config PATH` | global | Config file path. Falls back to `TOKENMAXING_CONFIG`, then the user config dir. |
| `-v`, `--verbose` | global | Debug logging on stderr. |
| `--deno PATH` | serve | Overrides `denoPath`. |

`serve` exits non-zero when no upstream server can be connected at startup or
when Deno cannot be found.

Logs go to **stderr**; stdout is reserved for MCP. In client logs you will see
lines such as:

```text
level=INFO msg="connected upstream server" server=filesystem tools=10
level=INFO msg="tokenmaxing gateway ready" config=/path/config.json configured=1 connected=1 deno=deno
level=WARN msg="upstream server unavailable" server=github error="..."
```

## Troubleshooting

| Symptom | Likely cause | Fix |
|---|---|---|
| `no upstream MCP servers could be connected` | Every `autoConnect` server failed, or all are `autoConnect: false` | Set at least one server to `autoConnect: true`; check its `command`/`url` and env; run the command manually |
| `deno executable not found` | Deno is missing or not on `PATH` | `brew install deno`, or pass `--deno /absolute/path/to/deno` |
| Client does not list `tokenmaxing` | Relative paths, client not restarted, or client config is invalid | Use absolute paths for binary, config, and Deno; restart the client; check `claude mcp list` / `opencode mcp list` |
| `spawn npx ENOENT` in a GUI client | GUI apps often have a minimal `PATH` | Use an absolute path to `npx`/`node`, or use a server binary instead of npx |
| First filesystem call is slow | `npx` downloading the package | Pre-run the server once (see [Filesystem](#filesystem)) |
| `npx` server fails with an engine error | The filesystem server requires Node 24+ | Upgrade Node, or use a server binary instead of npx |
| GitHub returns 401/403 | No token, expired token, or missing scopes | `gh auth login`, `gh auth status`; classic PAT needs `repo` (and `read:org` for org data; Docker users may also need `read:packages`) |
| `servers.github is undefined` in `execute` | Server is `autoConnect: false` and was never connected | Call `get_api` for that server before `execute` |
| `get_api` says the API is too large | Too many servers/tools requested | Pass fewer `servers`, or filter with `tools` |
| `execution timed out` | The script exceeded its deadline | Raise `timeoutMs` (max 120000), or fetch less data |
| Script uses `fetch`/`Deno` and fails | Only configured HTTP MCP hosts are reachable; `Deno` is hidden | Expected: call tools through `servers[...]`; `fetch` is limited to HTTP upstream hosts |
| Tools changed upstream but the model sees old ones | Tool lists are cached when a server connects | Restart `tokenmaxing` after changing an upstream's tools |
| `unknown flag: --code-mode` | Upgrading from an older version | Remove `--code-mode`; code mode is always on |
| Config not found | Wrong `--config` path or missing default file | Run `tokenmaxing config validate --config /absolute/path.json` |

Enable `-v` when investigating; logs stay on stderr.

## Security and privacy

- **Credentials stay in the proxy.** Upstream headers and env values are used
  by `tokenmaxing`, not by the sandboxed script. Code mode only sees call
  results.
- **The sandbox has no host access.** No filesystem, env, subprocesses, or FFI.
  Network access is limited to the `host:port` pairs of configured HTTP MCP
  servers; stdio-only setups have no sockets. Stdio upstreams are reachable only
  through the `servers` bridge. `Deno`, `eval`, and `Function` are
  hidden/disabled.
- **`execute` inherits upstream authority.** A script can call any connected
  upstream tool, including destructive ones. Use read-only modes where the
  upstream supports them (for example GitHub's `--read-only`), and prefer
  `autoConnect: false` for servers you do not want always available.
- **Config files can contain secrets.** Use `chmod 600`, keep them out of git,
  and prefer environment/credential wrappers.
- **The proxy's logs are local.** They go to stderr and include server names,
  tool counts, and errors — not tool arguments, script source, or results.
- **Trust boundary.** The proxy runs upstream commands with your user
  privileges; the sandbox trusts the local `deno` binary. Pin absolute paths in
  shared or GUI environments.

## Benchmarks

The repository includes token benchmarks using the `o200k_base` tokenizer and a
synthetic catalog. Run them yourself:

```bash
go test ./internal/gateway -run TestCodeModeTokenTable -v
```

The code-mode flow is four model requests regardless of how many upstream calls
the script makes (`search_servers`, `get_api`, `execute`, answer), and
intermediate results stay inside the script:

| catalog | calls | defs direct | defs code | flow direct | flow code | flow saved |
|---|--:|--:|--:|--:|--:|--:|
| 1×1 | 1 | 84 | 666 | 298 | 3355 | −1026% |
| 5×8 | 1 | 4203 | 666 | 8536 | 4915 | 42% |
| 5×8 | 3 | 4203 | 666 | 17480 | 4971 | 72% |
| 5×8 | 5 | 4203 | 666 | 26832 | 5027 | 81% |
| 10×10 | 3 | 10511 | 666 | 42712 | 5285 | 88% |
| 10×10 | 5 | 10511 | 666 | 64680 | 5343 | 92% |

Rules of thumb:

- Tiny catalogs (1–3 tools) are cheaper without a proxy.
- Code mode wins once a task chains a few calls: 72% savings for three calls on
  a 40-tool catalog, 92% for five calls on a 100-tool catalog.
- The fixed cost is small: three tool definitions (~666 tokens) and one
  `get_api` response per server. Ask for only the servers you need.

### Real MCP servers

`TestRealServerBenchmark` connects four real servers (filesystem, memory,
everything, and GitHub) and measures definitions, flow tokens, latency, and
correctness. Captured on 2026-12-01:

| Metric | Direct | Code mode | Saved |
|---|--:|--:|--:|
| Definitions (75 tools) | 56,312 | 666 | 98.8% |
| filesystem-read3 flow | 225,671 | 6,974 | 96.9% |
| github-report3 flow | 621,847 | 14,331 | 97.7% |

Median latency over three runs:

| Task | Direct | Code mode |
|---|--:|--:|
| filesystem-read3 (3 reads vs 1 script) | 8 ms | 35 ms |
| github-report3 (7 calls vs 1 script) | 3,312 ms | 1,558 ms |

Code mode costs a few tens of milliseconds of Deno startup on tiny local tasks,
and wins on network-bound chains because the script uses `Promise.all`.

Catalog size is the least favourable axis when the schemas are compact.
`TestSyntheticScalingBenchmark` generates single servers with 50, 70 and 150
tools:

| Tools | Defs direct | Defs code | `get_api` | Flow direct | Flow code | Saved |
|---|--:|--:|--:|--:|--:|--:|
| 50 | 7,482 | 666 | 3,824 | 30,123 | 15,111 | 49.8% |
| 70 | 10,477 | 666 | 5,319 | 42,103 | 19,596 | 53.5% |
| 150 | 22,423 | 666 | 11,297 | 89,887 | 37,530 | 58.2% |

The default `get_api` uses brief docs: the first ~120 characters of each tool
description and a ~40-character hint per property. `detail: "full"` copies the
upstream prose at extra cost. Savings grow with catalog size and call count,
and much more when the model needs one server out of several. Use `get_api`'s
`tools` filter when the names are already known.

See [docs/real-benchmark.md](docs/real-benchmark.md) for versions, method, and
caveats, or run the benchmarks yourself:

```bash
TOKENMAXING_REAL_BENCH=1 \
  go test ./internal/gateway -run TestRealServerBenchmark -v -timeout 10m
TOKENMAXING_REAL_BENCH=1 \
  go test ./internal/gateway -run TestSyntheticScalingBenchmark -v -timeout 5m
```

## Limitations

- **Tool lists are cached per connection.** Restart the proxy after an upstream
  changes its tools.
- **No direct tool calls.** Everything goes through `execute`; that is the point
  of the proxy, but it means a script is required even for a single call.
- **Lazy servers need `get_api` first** before `execute` can call them.
- **Sandbox limits are time- and size-based.** There is no hard memory cap.
- **Sandboxed code cannot import modules.** It reaches upstreams only through
  `servers[...]`.
- **stdio only on the client side.** Upstream HTTP is supported; the client
  still launches a local process.
- **No built-in OAuth flow.** Static headers and env are supported; use a
  wrapper for credential refresh.

## Development

```bash
go test ./...          # unit + integration tests (spawns real stdio servers)
go test -race ./...
go vet ./...
```

Deno tests skip automatically when `deno` is not installed. To run them:

```bash
brew install deno
go test ./internal/codemode -run TestRealDeno -v
go test ./internal/gateway -run TestExecuteOverStdioAndDeno -v
```

The real-server benchmark is opt-in because it downloads npm packages and may
call the GitHub API:

```bash
TOKENMAXING_REAL_BENCH=1 \
  go test ./internal/gateway -run TestRealServerBenchmark -v -timeout 10m
TOKENMAXING_REAL_BENCH=1 \
  go test ./internal/gateway -run TestSyntheticScalingBenchmark -v -timeout 5m
```

Layout:

```
main.go                     CLI entry point
cmd/                        Cobra commands: serve, config, version
internal/config/            config parsing, validation, path resolution
internal/upstream/          MCP client connections (stdio, HTTP)
internal/gateway/           server index, search_servers, get_api, execute
internal/codemode/          JSON Schema → TypeScript, Deno sandbox and bridge
docs/                       real-server benchmark report and methodology
```

## FAQ

**Does it work with Cursor / Windsurf / Zed / other clients?**
Any client that can launch a local stdio MCP server can run it. The setup is
the same command/args pair shown for Claude Desktop.

**Do I need Deno?**
Yes. Every `execute` call runs in a Deno process. There is no direct-call mode.

**Does the sandbox see my API keys?**
No. Keys stay in the proxy. The sandbox only sees results returned by upstream
tools.

**Can a script do damage?**
It can call any connected upstream tool, exactly as the model could with direct
tool calling. Use upstream read-only modes and lazy connections to limit scope.
Within the sandbox itself, network and filesystem access are denied.

**Why does it exit at startup?**
`serve` requires at least one upstream to connect and a working Deno binary.
Keep one server on `autoConnect: true`, and install Deno or pass `--deno`.

**Can I use several upstream servers?**
Yes. Add them all to `mcpServers`. `get_api` lets the model request only the
servers it needs.

**How do I update the tool catalog?**
Restart the proxy. Tool lists are captured when a server connects.

**Where did `call_tool` / `search_tools` go?**
They were removed. `get_api` + `execute` replace them: the model reads typed
declarations and writes code instead of calling tools one by one.

## Links

- [Model Context Protocol](https://modelcontextprotocol.io)
- [MCP Go SDK](https://github.com/modelcontextprotocol/go-sdk)
- [Deno](https://deno.com)
- [Cloudflare: Code Mode, the better way to use MCP](https://blog.cloudflare.com/code-mode/)
- [Official GitHub MCP server](https://github.com/github/github-mcp-server)
- [Reference MCP servers](https://github.com/modelcontextprotocol/servers)
