# CLI reference

`tokenmaxing` is a single binary with four commands:

```text
tokenmaxing serve      start the MCP proxy over stdio
tokenmaxing adopt      migrate MCP servers from other clients
tokenmaxing config     inspect the configuration
tokenmaxing version    print build information
```

`tokenmaxing` with no command, `tokenmaxing help`, and
`tokenmaxing <command> --help` print usage.

## Global flags

These flags are accepted by every command.

| Flag | Description |
|---|---|
| `--config PATH` | Configuration file. Overrides `TOKENMAXING_CONFIG` and the default path. |
| `-v`, `--verbose` | Enable debug logging on stderr. |
| `-h`, `--help` | Print help and exit. |

## Configuration path

`--config` and every command that reads the configuration resolve the file in
this order:

1. `--config <path>`
2. `TOKENMAXING_CONFIG` environment variable
3. The user configuration directory:
   - macOS: `~/Library/Application Support/tokenmaxing/config.json`
   - Linux: `$XDG_CONFIG_HOME/tokenmaxing/config.json`, usually
     `~/.config/tokenmaxing/config.json`
   - Windows: `%AppData%\tokenmaxing\config.json`

`serve` and `config validate` fail when the file is missing or invalid.
`adopt` creates the file and its directory when it has imported servers to
write.

## Environment variables

| Variable | Description |
|---|---|
| `TOKENMAXING_CONFIG` | Default configuration path when `--config` is omitted. |

## Exit status and output

- Exit code `0` means success.
- Exit code `1` means an error; the message is printed to stderr.
- `serve` reserves **stdout for the MCP protocol**. All logs go to stderr.
- `adopt` and `config validate` print their report to stdout.
- `serve` terminates when its stdin closes or on `SIGINT`/`SIGTERM`.

## `tokenmaxing serve`

```text
tokenmaxing serve [--config PATH] [--deno PATH] [-v]
```

Loads the configuration, connects the upstream MCP servers, and serves the
code-mode tools (`search_servers`, `get_api`, `execute`) over stdio.

| Flag | Description |
|---|---|
| `--config PATH` | Configuration file (global flag). |
| `--deno PATH` | Deno executable. Overrides `denoPath` from the configuration. |
| `-v`, `--verbose` | Debug logging on stderr (global flag). |

Behavior:

- Fails when the config is missing, invalid, or contains no servers.
- Fails when Deno cannot be found, before connecting any upstream.
- Connects every server whose `autoConnect` is omitted or `true`.
- Servers with `autoConnect: false` stay disconnected until `get_api` or an
  `execute` call targets them.
- Fails with `no upstream MCP servers could be connected` when no
  `autoConnect` server connected successfully. Keep at least one server on
  `autoConnect: true`.
- Logs the ready line and the `host:port` allowlist to stderr.
- Runs until the client closes stdin or sends `SIGINT`/`SIGTERM`.

Example:

```bash
tokenmaxing serve \
  --config /absolute/path/tokenmaxing.json \
  --deno /absolute/path/to/deno
```

## `tokenmaxing adopt`

```text
tokenmaxing adopt [harness...] [--config PATH] [--binary PATH] [--dry-run] [-v]
```

Migrates MCP servers from other clients into the tokenmaxing configuration and
replaces each client's MCP section with one `tokenmaxing` entry.

### Supported harnesses

| Name | Aliases | Configuration files |
|---|---|---|
| `claude-desktop` | `claude`, `desktop` | `<user config dir>/Claude/claude_desktop_config.json` — macOS `~/Library/Application Support/...`, Windows `%APPDATA%\Claude\...`, Linux `~/.config/Claude/...` |
| `claude-code` | `code` | `~/.claude.json` (user scope), `<cwd>/.mcp.json` (project scope) |
| `opencode` | — | `<cwd>/opencode.json`, `<cwd>/opencode.jsonc`, `<cwd>/.opencode/opencode.json[c]`, `~/.config/opencode/opencode.json[c]`, `<user config dir>/opencode/opencode.json[c]` |
| `cursor` | — | `~/.cursor/mcp.json`, `<cwd>/.cursor/mcp.json` |
| `windsurf` | — | `~/.codeium/windsurf/mcp_config.json` |

Without positional arguments, every supported client that has an existing
configuration file is considered. With arguments, only the named clients are
considered, and a named client without a configuration file is an error. Naming
the same harness twice has no additional effect.

All existing candidate files for a selected client are processed.

### Import rules

Claude Desktop, Claude Code, Cursor, and Windsurf use a top-level `mcpServers`
object. opencode uses a top-level `mcp` object.

| Client field | tokenmaxing field |
|---|---|
| `command` | `command` |
| `args` | `args` |
| `env` | `env` |
| `url` (and Windsurf `serverUrl`) | `url` |
| `headers` | `headers` |
| `description` | `description` |
| `autoConnect` | `autoConnect` |
| opencode `command: [binary, ...args]` | `command` + `args` |
| opencode `environment` | `env` |
| opencode `enabled: false` | skipped |

Entries named `tokenmaxing` are ignored and replaced by the new entry.

A server found in more than one place is imported once. If the definitions
differ, the first one wins and the report shows the conflict.

If any entry in a client file cannot be decoded, that **whole file is left
untouched**; servers are not partially imported and the file is not rewritten.
A warning explains which entry failed.

### Writes and backups

1. The tokenmaxing configuration is created or merged first. Existing servers
   with the same name are kept; new ones are added.
2. The tokenmaxing configuration is written atomically with mode `0600`.
3. Each client file is backed up to `<file>.bak`, then `<file>.bak.1`,
   `.bak.2`, and so on if earlier backups exist. Backups use mode `0600`.
4. Only the client's MCP section is replaced. Other keys, key order, whitespace,
   line endings, and comments outside that section are preserved. JSONC
   comments and trailing commas are accepted.
5. Client files are written atomically with their original permissions.

Close the client before running `adopt` so it does not overwrite the file from
memory, then restart it.

### Binary resolution

`--binary PATH` is written into client configurations after being converted to
an absolute path. The file must exist and, on non-Windows systems, be
executable.

When `--binary` is omitted:

1. The running executable is used if it is named `tokenmaxing` and does not
   live in a temporary directory.
2. Otherwise, `tokenmaxing` is looked up on `PATH`.
3. Otherwise `adopt` fails and asks for `--binary`.

Use `--binary` with `go run .` or when the binary is not on `PATH`.

### Flags

| Flag | Description |
|---|---|
| `--config PATH` | tokenmaxing configuration to create or merge into (global flag). The absolute path is written into every client config. |
| `--binary PATH` | tokenmaxing binary to write into client configs. |
| `--dry-run` | Print the plan and change nothing. |
| `-v`, `--verbose` | Accepted; `adopt` does not emit debug logs. |

### Defaults

| Option | Default |
|---|---|
| Harness arguments | All supported harnesses. Every client with an existing configuration file is considered; clients without one are skipped. |
| `--config` | `TOKENMAXING_CONFIG`, otherwise the user config dir: macOS `~/Library/Application Support/tokenmaxing/config.json`, Linux `$XDG_CONFIG_HOME/tokenmaxing/config.json` (usually `~/.config/tokenmaxing/config.json`), Windows `%AppData%\tokenmaxing\config.json`. |
| `--binary` | The running executable when it is named `tokenmaxing` and is not in a temporary directory; otherwise `tokenmaxing` from `PATH`; otherwise an error. |
| `--dry-run` | `false` — files are written. |
| `-v`, `--verbose` | `false`. |
| Imported `autoConnect` when the client omits it | Omitted in the tokenmaxing config, where the effective default is `true`. |
| opencode `enabled` when the client omits it | Treated as `true`; `enabled: false` servers are skipped. |
| Imported `description` when the client omits it | Empty. `adopt` does not invent descriptions. |
| Backup suffix | `.bak`, then `.bak.1`, `.bak.2`, and so on when earlier backups exist. |
| tokenmaxing config mode | `0600`. |
| Backup mode | `0600`. |
| Client file mode | Preserved from the original file. |
| Rewritten client entry | `<binary> serve --config <absolute config path>`. Claude Code entries include `"type": "stdio"`; opencode entries use `"type": "local"` and `"enabled": true`. |
| Exit code | `0` on success, `1` on error. |

### Output

```text
tokenmaxing config: /path/config.json
  + server-name (Claude Desktop)
  = existing-name (already configured)
  ! duplicate-name: kept Claude Desktop (/path), ignored opencode (/path)

client entry: /path/tokenmaxing serve --config /path/config.json

Claude Desktop: /path/claude_desktop_config.json
  imported server-name
  backed up to /path/claude_desktop_config.json.bak
  now launches tokenmaxing
```

- `+` server was added to the tokenmaxing config.
- `=` server was already present with the same definition.
- `!` name conflict; the first definition was kept.
- `skipped: ...` the file had no MCP servers or contained a malformed entry.
- `warning: ...` includes stdio commands that were not found on `PATH`.

### Limitations

- The command is a **migration tool**: it needs at least one importable
  upstream server. If every selected client contains only a `tokenmaxing`
  entry, it exits with `nothing to adopt` and writes nothing.
- Claude Code servers in the local scope
  (`projects.<cwd>.mcpServers` inside `~/.claude.json`) are not migrated.
  Re-add them with `claude mcp add -s user ...` first.
- Project-scoped files may be version controlled. Adoption writes an absolute
  binary path into them.
- Secrets from `env` and `headers` are copied into the tokenmaxing config.
  Keep that file private.

### Examples

```bash
# Preview every detected client
tokenmaxing adopt --dry-run

# Migrate Claude Desktop and opencode only
tokenmaxing adopt claude-desktop opencode --dry-run
tokenmaxing adopt claude-desktop opencode

# Use an explicit binary and target config
tokenmaxing adopt opencode \
  --binary /absolute/path/tokenmaxing \
  --config /absolute/path/tokenmaxing.json

# Use the aliases
tokenmaxing adopt claude code --dry-run
```

## `tokenmaxing config validate`

```text
tokenmaxing config validate [--config PATH]
```

Loads and validates the configuration file without connecting to any upstream
server.

Prints a success line to stdout:

```text
/absolute/path/tokenmaxing.json: ok, 2 MCP server(s) configured, deno=deno
```

If the Deno executable cannot be found, prints a warning to stderr but still
exits successfully. Missing or invalid configuration files, invalid server
definitions, and unsupported URL schemes exit with code `1`.

Examples:

```bash
tokenmaxing config validate
tokenmaxing config validate --config /absolute/path/tokenmaxing.json
```

## `tokenmaxing version`

```text
tokenmaxing version
```

Prints:

```text
tokenmaxing dev (commit none, built unknown, go1.25.8)
```

Build metadata can be set at link time:

```bash
go build -ldflags "\
  -X github.com/rLukoyanov/tokenmaxing/cmd.version=1.0.0 \
  -X github.com/rLukoyanov/tokenmaxing/cmd.commit=$(git rev-parse --short HEAD) \
  -X github.com/rLukoyanov/tokenmaxing/cmd.date=$(date -u +%Y-%m-%dT%H:%M:%SZ)" \
  -o tokenmaxing .
```
