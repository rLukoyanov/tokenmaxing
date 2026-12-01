# tokenmaxing

**An MCP proxy that cuts the tokens your agent spends on tools.**

`tokenmaxing` sits between your MCP client and your MCP servers. Instead of
sending every upstream tool definition on every request — and re-sending every
intermediate tool result on every turn — it exposes a small, stable interface:

- **Discovery mode** hides the whole catalog behind four tools. The model
  searches, reads a schema, then calls the tool.
- **Code mode** converts upstream schemas into a TypeScript API and runs the
  model's script in a disposable Deno sandbox. The model chains as many upstream
  calls as it needs inside one script; intermediate results never enter its
  context.

It speaks MCP over stdio, so it works with any client that can launch a local
MCP server: Claude Desktop, Claude Code, opencode, MCP Inspector, and others.

## Contents

- [Why tokenmaxing](#why-tokenmaxing)
- [How it works](#how-it-works)
- [Requirements](#requirements)
- [Install](#install)
- [Quick start](#quick-start)
- [Choose a mode](#choose-a-mode)
- [Configuration](#configuration)
- [Connect your client](#connect-your-client)
- [Discovery mode reference](#discovery-mode-reference)
- [Code mode guide](#code-mode-guide)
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
when the model uses one tool:

| Catalog | Tool definitions |
|---|--:|
| 10 tools | ~1k tokens |
| 40 tools | ~4.2k tokens |
| 100 tools | ~10.5k tokens |

Multi-step tasks are worse. In a direct setup, every tool result is appended to
the conversation and re-sent on the next turn. `tokenmaxing` attacks both costs:

- **Fewer definitions**: the client sees 3–4 tools instead of the catalog
  (6 in `alongside` mode).
- **Fewer round trips**: in code mode, one `execute` call can run a whole chain.
- **Smaller context**: intermediate results stay inside the proxy or sandbox.

The trade-off is a fixed discovery/setup cost. On tiny catalogs the proxy costs
more than direct tools; on large catalogs and chained tasks it saves a lot. See
[Benchmarks](#benchmarks).

## How it works

```
MCP client (Claude Desktop, Claude Code, opencode, ...)
        │  stdio
        ▼
┌──────────────────────────────────────────────┐
│ tokenmaxing                                  │
│                                              │
│  discovery mode:  search_servers             │
│                   search_tools               │
│                   get_tool_details           │
│                   call_tool                  │
│                                              │
│  code mode:       search_servers             │
│                   get_api  → TypeScript      │
│                   execute  → Deno sandbox    │
└──────────────────────────────────────────────┘
        │  stdio (command) or HTTP (url)
        ▼
upstream MCP servers (filesystem, GitHub, databases, ...)
```

Code mode adds one more hop:

```
execute { code }
   → Deno process (no network, no filesystem, no env)
   → await servers["github"]["search_repositories"]({...})
   → tokenmaxing bridge
   → upstream MCP server
```

The sandbox can only reach the upstream servers the proxy connects it to. API
tokens and headers stay in the proxy process.

## Requirements

- **Go 1.25.8+** to build from source. This repository does not publish release
  binaries yet.
- **Node.js 24+ / npx** only if an upstream you configure is an npm package,
  such as the filesystem server used in the quick start. The current
  filesystem server declares `"node": ">=24"`.
- **Deno 2.x** only for code mode. Discovery mode does not need Deno.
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

Verify:

```bash
tokenmaxing version
tokenmaxing --help
```

> Use **absolute paths** for the binary and the config file in client
> configurations. GUI-launched clients often have a minimal `PATH`.

## Quick start

This is the shortest path to a working setup. It uses the official filesystem
MCP server as the upstream and discovery mode (no Deno required).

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
> will point at `tokenmaxing` itself — see the next step.

### 2. Validate and smoke-test

```bash
tokenmaxing config validate --config ./tokenmaxing.json
# tokenmaxing.json: ok, 1 MCP server(s) configured, codeMode=off
```

Start it manually once:

```bash
tokenmaxing serve --config ./tokenmaxing.json -v
```

You should see the upstream connect. The process speaks MCP on stdout; stop it
with `Ctrl+C`. If it exits with `no upstream MCP servers could be connected`,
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

Restart the client and try:

> List the files in my demo directory and read `hello.txt`.

The client should call `search_servers` → `search_tools` → `call_tool` rather
than seeing the upstream filesystem tools directly.

## Choose a mode

| Mode | Client sees | Setup | Best for |
|---|---|---|---|
| `off` (default) | `search_servers`, `search_tools`, `get_tool_details`, `call_tool` | None | Trying it out; avoiding Deno; catalogs where you want explicit discovery |
| `only` | `search_servers`, `get_api`, `execute` | Deno | Chained tasks; large catalogs; the full Code Mode experience |
| `alongside` | all six tools above | Deno | Comparing both, or migrating gradually |

Recommendations:

- **Start with `off`.** It proves the proxy works with your client and
  upstreams.
- **Switch to `only`** when the model needs to chain calls or when the upstream
  catalog is large. This is where the biggest savings are.
- **Use `alongside`** if you want the discovery fallback while testing code
  mode.

**Upgrading from an earlier version?** Nothing changes by default: `codeMode`
defaults to `off`, and the four discovery tools keep working. Enable `only`
when Deno is installed and you want the code-mode workflow.

## Configuration

`tokenmaxing` is configured with a JSON file. It is compatible with Claude
Desktop's `mcpServers` format, so existing server blocks can be reused. Unknown
fields are ignored.

```json
{
  "codeMode": "off",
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
| `codeMode` | `"off"` | `off`, `only`, or `alongside`. See [Choose a mode](#choose-a-mode). |
| `denoPath` | `"deno"` | Deno executable used by code mode. Use an absolute path for GUI clients. |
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
  in `search_tools(server=...)`, `get_tool_details(server=...)`,
  `call_tool`, `get_api`, or when a sandboxed call needs it.

> **At least one upstream must connect at startup.** `serve` exits with
> `no upstream MCP servers could be connected` when every `autoConnect` server
> fails, or when all servers are `autoConnect: false`. Keep the server you use
> most on `autoConnect: true`.

> **In code mode, lazy servers are not in the `execute` manifest yet.** Call
> `get_api` for the server first; that connects it. Then `execute` can call
> `servers["name"][...]`.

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

Inspect the tool list, call `search_servers`, and check the responses.

### Any other stdio client

Use the same command/args pair. If the client supports remote HTTP MCP servers,
it still needs to launch this proxy locally; `tokenmaxing` itself is a stdio
server.

## Discovery mode reference

Discovery mode is the default. The client sees four tools.

### `search_servers`

Find an upstream server by name or description.

```json
{ "query": "filesystem", "limit": 5 }
```

Returns compact summaries: `name`, `description`, `transport`, `autoConnect`,
`connected`, `toolCount`, and `error` when a connection failed. An empty query
lists all servers.

### `search_tools`

Find tools across connected servers.

```json
{ "query": "read a file", "server": "filesystem", "limit": 5 }
```

Returns `server`, `name`, and `description`. Naming a disconnected server
connects it first. Without `server`, only already connected servers are
searched.

### `get_tool_details`

Read a tool's full input schema.

```json
{ "tool": "read_text_file", "server": "filesystem" }
```

An exact, case-insensitive name match is preferred; otherwise substring matches
are returned.

### `call_tool`

Invoke an upstream tool and relay the result unchanged.

```json
{
  "server": "filesystem",
  "tool": "read_text_file",
  "arguments": { "path": "/tmp/notes.txt" }
}
```

The result includes a joined text block plus `structuredContent` when the
upstream provides one, and `isError` when the upstream tool failed.

### Typical flow

```
search_servers    → filesystem (connected, 10 tools)
search_tools      → filesystem/read_text_file
get_tool_details  → full inputSchema
call_tool         → upstream result
```

Five model turns including the final answer. That is the cost discovery mode
pays for a small, stable tool interface.

## Code mode guide

Code mode follows Cloudflare's
[Code Mode](https://blog.cloudflare.com/code-mode/) idea: give the model a
typed API and let it write code instead of emitting one tool call per turn.
LLMs have seen far more TypeScript than tool-call syntax, and code can loop,
branch, and parallelize without sending intermediate results back to the model.

### 1. Install Deno

```bash
# macOS
brew install deno

# Linux / macOS
curl -fsSL https://deno.land/install.sh | sh

# Windows (PowerShell)
irm https://deno.land/install.ps1 | iex
```

```bash
deno --version
```

Deno is not bundled. `deno` must be on `PATH`, or set `denoPath` / `--deno`.

### 2. Enable code mode

```json
{
  "codeMode": "only",
  "mcpServers": { "...": {} }
}
```

Or override at startup:

```bash
tokenmaxing serve --config ./tokenmaxing.json --code-mode only
tokenmaxing serve --config ./tokenmaxing.json --code-mode only \
  --deno /opt/homebrew/bin/deno
```

`serve` fails fast with a clear error when code mode is enabled and Deno is
missing.

### 3. Use the two-step flow

```
search_servers  { "query": "github" }
get_api         { "servers": ["github"] }
execute         { "code": "..." }
```

`get_api` returns TypeScript declarations:

```ts
declare const servers: {
  github: {
    /** Search repositories */
    search_repositories(
      input: Tokenmaxing.GithubSearchRepositoriesInput
    ): Promise<Tokenmaxing.CallResult>;
  };
};
```

Then `execute` runs a script:

```json
{
  "code": "const r = await servers.github.search_repositories({ query: \"mcp language:go\", perPage: 3 });\nconsole.log(r.text);",
  "timeoutMs": 30000
}
```

Or, with parallel calls and only a summary returned:

```ts
const search = await servers.github.search_repositories({
  query: "model context protocol language:go",
  perPage: 5,
  minimal_output: true,
});

const repos = JSON.parse(search.text).items.slice(0, 3);
const rows = await Promise.all(
  repos.map(async (repo: any) => {
    const [owner, name] = repo.full_name.split("/");
    const release = await servers.github.get_latest_release({ owner, repo: name });
    return { repo: repo.full_name, stars: repo.stargazers_count, release: release.text };
  }),
);

console.log(JSON.stringify(rows, null, 2));
```

### What `execute` guarantees

- **Fresh process per call.** No state leaks between executions.
- **Promises.** `await` and `Promise.all` work; calls can run in parallel.
- **Result shape.** Each call resolves to
  `{ text, structuredContent?, isError?, content? }`; `text` joins all text
  blocks.
- **Console only.** `console.log/info/warn/error/debug` output is returned. The
  value of `return` and the final expression are not returned.
- **TypeScript.** Type annotations are stripped by Deno. `import`, `export`,
  `require`, `Deno.*`, `eval`, and `Function` are unavailable.
- **Limits.** 30 s default timeout (max 120 s), 100 upstream calls per run,
  64 KiB captured output, 256 KiB `get_api` output.
- **Errors as tool results.** A thrown script, timeout, oversized API, or
  sandbox failure marks the tool result `isError` so the model can recover.

### Security model

Each run is a separate Deno process with **every permission denied**:

- no network
- no filesystem reads or writes
- no environment access
- no subprocesses
- no FFI

The only exit is the `servers` bridge back to the proxy, which holds the
upstream credentials. The `Deno` global is hidden, `eval`/`Function` are
disabled, the wire protocol uses marker-prefixed JSON lines, and the script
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
arguments to hide the write tools. Use `get_api` (code mode) or `search_tools`
(discovery mode) to see the exact set.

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

`--read-only` prevents writes from a code-mode script. Remove it to allow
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
tokenmaxing serve [--config PATH] [--code-mode off|only|alongside] [--deno PATH] [-v]
tokenmaxing config validate [--config PATH]
tokenmaxing version
```

| Flag | Scope | Description |
|---|---|---|
| `--config PATH` | global | Config file path. Falls back to `TOKENMAXING_CONFIG`, then the user config dir. |
| `-v`, `--verbose` | global | Debug logging on stderr. |
| `--code-mode MODE` | serve | Overrides `codeMode` from the config. |
| `--deno PATH` | serve | Overrides `denoPath`. |

`serve` exits non-zero when no upstream server can be connected at startup.

Logs go to **stderr**; stdout is reserved for MCP. In client logs you will see
lines such as:

```text
level=INFO msg="connected upstream server" server=filesystem tools=10
level=WARN msg="upstream server unavailable" server=github error="..."
```

## Troubleshooting

| Symptom | Likely cause | Fix |
|---|---|---|
| `no upstream MCP servers could be connected` | Every `autoConnect` server failed, or all are `autoConnect: false` | Set at least one server to `autoConnect: true`; check its `command`/`url` and env; run the command manually |
| Client does not list `tokenmaxing` | Relative paths, client not restarted, or client config is invalid | Use absolute paths for binary and config; restart the client; check `claude mcp list` or client logs |
| `spawn npx ENOENT` in a GUI client | GUI apps often have a minimal `PATH` | Use an absolute path to `npx`/`node`, or use a server binary instead of npx |
| First filesystem call is slow | `npx` downloading the package | Pre-run the server once, or install it globally |
| `deno executable not found` | Code mode enabled without Deno | Install Deno or pass `--deno /absolute/path/to/deno` |
| GitHub returns 401/403 | No token, expired token, or missing scopes | `gh auth login`, `gh auth status`; classic PAT needs `repo` (and `read:org` for org data; Docker users may also need `read:packages`) |
| `npx` server fails with an engine error | The filesystem server requires Node 24+ | Upgrade Node, or use a server binary instead of npx |
| `servers.github is undefined` in `execute` | Server is `autoConnect: false` and was never connected | Call `get_api` for that server before `execute` |
| `get_api` says the API is too large | Too many servers/tools requested | Pass fewer `servers`, or filter with `tools` |
| `execution timed out` | The script exceeded its deadline | Raise `timeoutMs` (max 120000), or fetch less data |
| Script uses `fetch`/`Deno` and fails | Sandbox denies network and hides host APIs | Expected: call upstream tools through `servers[...]` |
| Tools changed upstream but the model sees old ones | Tool lists are cached when a server connects | Restart `tokenmaxing` after changing an upstream's tools |
| Config not found | Wrong `--config` path or missing default file | Run `tokenmaxing config validate --config /absolute/path.json` |

Enable `-v` when investigating; logs stay on stderr.

## Security and privacy

- **Credentials stay in the proxy.** Upstream headers and env values are used
  by `tokenmaxing`, not by the sandboxed script. Code mode only sees call
  results.
- **The sandbox has no host access.** No network, filesystem, env, subprocesses,
  or FFI. `Deno`, `eval`, and `Function` are hidden/disabled.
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
go test ./internal/gateway -run TestTokenSpendWithAndWithoutGateway -v
go test ./internal/gateway -run TestCodeModeTokenTable -v
```

Discovery mode (definitions and full flow):

<details>
<summary>Show discovery-mode table</summary>

| catalog | defs direct | defs gateway | defs saved | flow direct | flow gateway | flow saved |
|---|--:|--:|--:|--:|--:|--:|
| 1×1 | 84 | 866 | −931% | 298 | 5243 | −1659% |
| 1×4 | 423 | 866 | −105% | 976 | 5523 | −466% |
| 2×4 | 843 | 866 | −3% | 1816 | 5703 | −214% |
| 3×4 | 1263 | 866 | 31% | 2656 | 5839 | −120% |
| 5×8 | 4203 | 866 | 79% | 8536 | 5800 | 32% |
| 10×10 | 10511 | 866 | 92% | 21152 | 5855 | 72% |

</details>

Code mode (four model requests regardless of script length):

| catalog | calls | defs direct | defs code | flow direct | flow code | flow saved |
|---|--:|--:|--:|--:|--:|--:|
| 1×1 | 1 | 84 | 627 | 298 | 3371 | −1031% |
| 5×8 | 1 | 4203 | 627 | 8536 | 5563 | 35% |
| 5×8 | 3 | 4203 | 627 | 17480 | 5619 | 68% |
| 5×8 | 5 | 4203 | 627 | 26832 | 5675 | 79% |
| 10×10 | 3 | 10511 | 627 | 42712 | 6233 | 85% |
| 10×10 | 5 | 10511 | 627 | 64680 | 6291 | 90% |

Rules of thumb:

- Tiny catalogs (1–3 tools) are cheaper without a proxy.
- Discovery mode starts winning on definitions around 12 tools and on full
  flows around 40 tools.
- Code mode's definitions are slightly cheaper than discovery's (627 vs 866
  tokens), but its flow adds a `get_api` step, so single-call tasks can cost
  more. It wins quickly when a task chains calls: 68% savings for three calls on
  a 40-tool catalog, 90% for five calls on a 100-tool catalog.
- `get_api` declarations are generated per request; ask for the servers you
  need, not everything.

## Limitations

- **Tool lists are cached per connection.** Restart the proxy after an upstream
  changes its tools.
- **Discovery results are relayed unchanged.** `call_tool` does not compress
  upstream output; use code mode when intermediate results are large.
- **No runtime enable/disable.** `autoConnect` and `codeMode` are startup
  settings.
- **Code mode needs Deno** and a restart to change modes.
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

Layout:

```
main.go                     CLI entry point
cmd/                        Cobra commands: serve, config, version
internal/config/            config parsing, validation, path resolution
internal/upstream/          MCP client connections (stdio, HTTP)
internal/gateway/           tool index, discovery tools, lazy connections
internal/codemode/          JSON Schema → TypeScript, Deno sandbox and bridge
```

## FAQ

**Does it work with Cursor / Windsurf / Zed / other clients?**
Any client that can launch a local stdio MCP server can run it. The setup is
the same command/args pair shown for Claude Desktop.

**Do I need Deno?**
Only for code mode. Discovery mode is pure Go and has no external runtime.

**Does the sandbox see my API keys?**
No. Keys stay in the proxy. The sandbox only sees results returned by upstream
tools.

**Can a script do damage?**
It can call any connected upstream tool, exactly as the model could through
`call_tool`. Use upstream read-only modes and lazy connections to limit scope.
Within the sandbox itself, network and filesystem access are denied.

**Why does it exit at startup?**
`serve` requires at least one upstream to connect. Keep one server on
`autoConnect: true`, or check that its `command`/`url` works.

**Can I use several upstream servers?**
Yes. Add them all to `mcpServers`. Code mode's `get_api` lets the model request
only the servers it needs.

**How do I update the tool catalog?**
Restart the proxy. Tool lists are captured when a server connects.

## Links

- [Model Context Protocol](https://modelcontextprotocol.io)
- [MCP Go SDK](https://github.com/modelcontextprotocol/go-sdk)
- [Deno](https://deno.com)
- [Cloudflare: Code Mode, the better way to use MCP](https://blog.cloudflare.com/code-mode/)
- [Official GitHub MCP server](https://github.com/github/github-mcp-server)
- [Reference MCP servers](https://github.com/modelcontextprotocol/servers)
