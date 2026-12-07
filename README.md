# tokenmaxing

**An MCP proxy that turns upstream tools into a TypeScript API and runs your
agent's code in a sandbox.**

`tokenmaxing` sits between your MCP client and your MCP servers. Instead of
sending every tool definition on every request — and every intermediate result
on every turn — it exposes three tools:

- `search_servers` — find an upstream server.
- `get_api` — read the TypeScript declarations for its tools.
- `execute` — run async TypeScript in a disposable Deno sandbox.

A script can call as many upstream tools as it needs. Intermediate results stay
inside the sandbox; only what the script writes to `console` returns to the
model. With 75 real tools, the tool definitions shrink from 56,312 to 666
tokens. See [docs/real-benchmark.md](docs/real-benchmark.md) for measurements.

It speaks MCP over stdio, so it works with any client that can launch a local
MCP server: Claude Desktop, Claude Code, opencode, Cursor, Windsurf, MCP
Inspector, and others.

## Contents

- [How it works](#how-it-works)
- [Requirements](#requirements)
- [Install](#install)
- [Quick start](#quick-start)
- [Migrate existing configs](#migrate-existing-configs)
- [Configuration](#configuration)
- [Connect your client](#connect-your-client)
- [Tools](#tools)
- [CLI reference](#cli-reference)
- [Troubleshooting](#troubleshooting)
- [Security](#security)
- [Development](#development)

## How it works

```
MCP client
    │ stdio
    ▼
tokenmaxing
    │  search_servers → get_api → execute
    │                              │
    │                              ▼
    │                     Deno sandbox
    │      (no filesystem; network only to HTTP MCP hosts)
    ▼
upstream MCP servers (stdio command or HTTP url)
```

Compared with direct tool calling:

- **Three definitions**, not the whole catalog.
- **One round trip for a chain**: a script loops, branches, and calls tools in
  parallel without asking the model between steps.
- **Smaller context**: intermediate results never enter the conversation.

The trade-off is a fixed setup cost. Tiny catalogs are cheaper without a proxy;
large catalogs and multi-call tasks win clearly.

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

If the script is not executable, run `sh install.sh`. It requires a POSIX
shell (macOS/Linux); on Windows, build manually. Restart the shell (or run the
printed `export PATH=...` command) after installation.

To build manually instead:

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

Create `tokenmaxing.json`:

```json
{
  "mcpServers": {
    "filesystem": {
      "command": "npx",
      "args": [
        "-y",
        "@modelcontextprotocol/server-filesystem",
        "/absolute/path/to/workspace"
      ],
      "description": "Read and write files in my workspace"
    }
  }
}
```

Validate it:

```bash
tokenmaxing config validate --config /absolute/path/tokenmaxing.json
```

Then connect your client ([below](#connect-your-client)), restart it, and ask:

> List the files in my workspace and read `hello.txt`.

The model should call `search_servers` → `get_api` → `execute`.

## Migrate existing configs

`tokenmaxing adopt` moves MCP servers from other clients behind the proxy:

```bash
tokenmaxing adopt --dry-run              # show the plan
tokenmaxing adopt                        # every detected client
tokenmaxing adopt claude-desktop opencode
```

For each client it:

1. copies the MCP server entries into the tokenmaxing config;
2. replaces the client's MCP section with one `tokenmaxing` entry;
3. saves the original as `<file>.bak`.

Only the MCP section is replaced; other settings and comments elsewhere are
preserved. Close the client before running `adopt`, then restart it afterwards.

| Harness | Configuration files |
|---|---|
| `claude-desktop` | `~/Library/Application Support/Claude/claude_desktop_config.json` (macOS), `%APPDATA%\Claude\...`, `~/.config/Claude/...` |
| `claude-code` | `~/.claude.json` (user scope), `./.mcp.json` (project scope) |
| `opencode` | project `opencode.json[c]`, `.opencode/opencode.json[c]`, global `~/.config/opencode/opencode.json[c]` |
| `cursor` | `~/.cursor/mcp.json`, `./.cursor/mcp.json` |
| `windsurf` | `~/.codeium/windsurf/mcp_config.json` |

Flags:

| Flag | Default | Description |
|---|---|---|
| `--dry-run` | `false` | Show what would change without writing. |
| `--binary PATH` | running binary, else `tokenmaxing` on `PATH` | Binary path to put in client configs. Useful with `go run`. |
| `--config PATH` | `TOKENMAXING_CONFIG`, else user config dir | tokenmaxing config to merge into (global flag). |

Without arguments, every supported client with an existing config is
considered. Full flags, defaults, and behavior: [docs/cli.md](docs/cli.md#defaults).

Notes:

- Existing tokenmaxing servers are kept on a name conflict; the report shows
  which source was ignored.
- Disabled opencode servers are not imported.
- A client file with an unreadable server entry is left untouched instead of
  silently dropping that server.
- Secrets from `env` and `headers` are copied into the tokenmaxing config,
  which is written with mode `0600`.
- Claude Code servers in the local scope (`projects.<cwd>.mcpServers` inside
  `~/.claude.json`) are not migrated. Re-add them with
  `claude mcp add -s user ...` first.
- Project-scoped files may be under version control. Adoption writes absolute
  paths into them, so review the changed file before committing.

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
    "remote": {
      "url": "https://example.com/mcp",
      "headers": { "Authorization": "Bearer YOUR_TOKEN" },
      "description": "Remote MCP server",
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

## Connect your client

Any local stdio client can launch:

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

Edit `opencode.json` (project) or `~/.config/opencode/opencode.json` (global):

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

### Other clients

Use the same command/args pair. Cursor, Windsurf, Zed, and MCP Inspector all
work; see the [migration table](#migrate-existing-configs) for their config
paths. `tokenmaxing` itself is always a local stdio server.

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

- Tools return Promises; `Promise.all` works.
- Results have the shape `{ text, structuredContent?, isError?, content? }`.
- Only `console.log/info/warn/error/debug` output is returned.
- `import`, `export`, `require`, `Deno.*`, `eval`, and `Function` are
  unavailable.
- `timeoutMs` defaults to 30000 and is clamped to 120000. Each run has a
  100-call limit.

## CLI reference

Full reference — discovery rules, import behavior, backups, output, and exit
codes: **[docs/cli.md](docs/cli.md)**.

```text
tokenmaxing serve [--config PATH] [--deno PATH] [-v]
tokenmaxing adopt [harness...] [--config PATH] [--binary PATH] [--dry-run] [-v]
tokenmaxing config validate [--config PATH]
tokenmaxing version
```

| Flag | Scope | Description |
|---|---|---|
| `--config PATH` | global | Config path. Falls back to `TOKENMAXING_CONFIG`, then the user config dir. |
| `-v`, `--verbose` | global | Debug logging on stderr. |
| `-h`, `--help` | global | Print help. |
| `--deno PATH` | serve | Overrides `denoPath`. |
| `--binary PATH` | adopt | Binary to write into client configs. |
| `--dry-run` | adopt | Show the plan without writing. |

`serve` reserves stdout for MCP; all logs go to stderr. Exit code `1` means an
error. `serve` runs until stdin closes or it receives `SIGINT`/`SIGTERM`, and
exits non-zero when no upstream connects or Deno cannot be found.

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
- **The sandbox has no host access.** No filesystem, env, subprocesses, or FFI.
  Network is limited to configured HTTP MCP hosts.
- **`execute` inherits upstream authority.** A script can call any connected
  tool, including destructive ones. Use upstream read-only modes and
  `autoConnect: false` to limit scope.
- **Config files can contain secrets.** Use `chmod 600` and keep them out of
  git.
- **Trust boundary.** Upstream commands run with your user privileges, and the
  sandbox trusts the local `deno` binary. Pin absolute paths in shared
  environments.

Known limits: no hard memory cap (only a timeout), no direct tool calls, no
built-in OAuth, and sandboxed code cannot import modules.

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
