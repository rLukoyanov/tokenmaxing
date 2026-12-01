# Real-server benchmark

This benchmark connects `tokenmaxing` to real MCP servers and measures the
things that matter in production: tool-definition tokens, model-flow tokens,
wall-clock latency, and whether the sandbox returns correct results.

It complements the synthetic benchmark in
`internal/gateway/tokenbench_test.go`: the synthetic catalog is deterministic
and cheap to run, while this one shows how real servers behave.

## Environment

Captured on 2026-12-01.

| Component | Version |
|---|---|
| tokenmaxing | branch `feat/code-mode` |
| Go | 1.25.8 |
| Deno | 2.9.8 |
| OS | macOS (Darwin 25.5.0, arm64) |
| `@modelcontextprotocol/server-filesystem` | 2.4.1 |
| `@modelcontextprotocol/server-memory` | 2.2.2 |
| `@modelcontextprotocol/server-everything` | 2.4.0 |
| `github/github-mcp-server` | 1.14.0 |
| Tokenizer | `o200k_base` |

All servers ran locally over stdio. GitHub used the read-only default toolset.

## Method

1. Connect to four upstream servers through `gateway.NewUpstreams`.
2. **Direct definitions**: tokenize the JSON of every upstream tool.
3. **Code-mode definitions**: tokenize the three tools the gateway advertises
   (`search_servers`, `get_api`, `execute`).
4. **`get_api` cost**: call `get_api` for each server and tokenize the returned
   TypeScript. The figures use the default brief docs (120-character tool
   descriptions, 40-character property hints); a separate run measured the full
   prose for comparison.
5. Run two tasks three times each and take the median latency:
   - **filesystem-read3**: read three markdown files and report non-empty line
     counts.
   - **github-report3**: search Go repositories for MCP, then report stars,
     latest release, and latest commit for the top three.
6. **Flow tokens**: sum the input tokens of every model request. A direct flow
   re-sends definitions plus all previous calls and results on each turn. Code
   mode sends definitions, one `get_api` response, one `execute` call, and the
   script output. Intermediate results stay inside the sandbox.
7. **Correctness**: assert the script output matches the files read directly and
   that GitHub repository names agree with the direct search.

Reproduce:

```bash
# GitHub is optional; the benchmark skips it if gh is not authenticated
gh auth login

TOKENMAXING_REAL_BENCH=1 \
  go test ./internal/gateway -run TestRealServerBenchmark -v -timeout 10m
```

The test warms the `npx` cache itself before connecting, so a cold machine
works too. Set `TOKENMAXING_GITHUB_MCP` to an absolute wrapper path if it is not
at `~/.local/bin/tokenmaxing-github-mcp`.

## Definitions

The four real servers expose **75 tools**. Definitions alone cost 56,312
tokens; code mode replaces them with 666 tokens.

| Server | Tools | Definition tokens | `get_api` tokens (brief) |
|---|--:|--:|--:|
| everything | 23 | 16,544 | 1,362 |
| github | 27 | 32,170 | 3,409 |
| filesystem | 16 | 4,282 | 1,043 |
| memory | 9 | 3,316 | 699 |
| **all upstreams** | **75** | **56,312** | **6,513** |
| **gateway (3 tools)** | **3** | **666** | — |

Definition savings: **98.8%**.

Notes:

- GitHub is the largest contributor: verbose descriptions and schemas.
- Requesting every API costs 6,513 tokens — far below the full catalog — and a
  task normally requests one server at a time (0.7k–3.4k tokens).
- `get_api` is requested per server only when needed.
- Real definitions are far heavier than the synthetic catalog (100 synthetic
  tools ≈ 10.5k tokens). That is the point of measuring both.
- The default is **brief docs**: first ~120 characters of each tool description
  and a ~40-character hint per property. `detail: "full"` restores the upstream
  prose.

## Scaling with catalog size

`TestSyntheticScalingBenchmark` starts a generated MCP server with exactly 50,
70 and 150 tools and runs the same three-call task. The generated schemas are
intentionally compact, so this isolates catalog size.

| Tools | Defs direct | Defs code | `get_api` | Flow direct (3 calls) | Flow code | Saved | Direct ms | Code ms |
|---|--:|--:|--:|--:|--:|--:|--:|--:|
| 50 | 7,482 | 666 | 3,824 | 30,123 | 15,111 | 49.8% | 0 | 32 |
| 70 | 10,477 | 666 | 5,319 | 42,103 | 19,596 | 53.5% | 0 | 32 |
| 150 | 22,423 | 666 | 11,297 | 89,887 | 37,530 | 58.2% | 1 | 32 |

With brief docs, `get_api` is cheaper than the direct definitions even at 50
tools (3,824 vs 7,482). Before the compact generator and doc budget it was
larger (8,637), which made this the least favourable case for code mode.

- Savings grow with tool count because the three gateway definitions stay fixed
  while direct definitions scale linearly.
- `detail: "full"` brings the old cost back: the same 50-tool catalog produced
  8,637 tokens with full upstream prose. Brief docs are the default for a
  reason.
- The real four-server run above is even better for the proxy because the model
  requests one server's API instead of re-sending every server's definitions,
  and because real servers (especially GitHub) have very verbose schemas.
- When tool names are already known, `get_api`'s `tools` filter avoids paying
  for the whole catalog.

Run it:

```bash
TOKENMAXING_REAL_BENCH=1 \
  go test ./internal/gateway -run TestSyntheticScalingBenchmark -v -timeout 5m
```

## Tasks

| Task | Calls (direct / code) | Direct flow tokens | Code flow tokens | Saved | Direct latency | Code latency |
|---|--:|--:|--:|--:|--:|--:|
| filesystem-read3 | 3 / 1 | 225,671 | 6,974 | 96.9% | 8 ms | 35 ms |
| github-report3 | 7 / 1 | 621,847 | 14,331 | 97.7% | 3,312 ms | 1,558 ms |

Latency is the median of three runs:

- Direct latency is the time spent in upstream tool calls.
- Code latency is the time spent in `execute`, including Deno startup and the
  upstream calls made inside the script. It excludes the separate `get_api`
  call.
- The first filesystem `execute` took 188 ms (cold Deno); later runs settled
  around 36 ms.

## What the numbers say

1. **Definition bloat dominates.** With four real servers, simply listing the
   tools costs more than 56k input tokens on every request. The proxy sends
   666 instead.
2. **Intermediate results dominate multi-step GitHub work.** The direct flow
   re-sends large repository JSON on every turn; the sandbox keeps it local and
   returns only a compact report.
3. **Code mode has a small fixed latency cost.** For a tiny local task it is
   slower than three direct reads (35 ms vs 8 ms) because it starts a Deno
   process.
4. **Parallelism pays off on network-bound work.** The GitHub task makes six
   API calls with `Promise.all` inside `execute` and finishes about 2× faster
   than the direct, sequential flow. GitHub latency varies between runs, so
   treat this as an order of magnitude.
5. **Docs were the biggest hidden cost.** With full upstream prose, comments
   were about 79% of a 50-tool `get_api` response (5,095 of 6,429 tokens). The
   compact generator plus brief docs cut that response to 3,824 tokens, and
   inlined types removed the interface boilerplate around it.
6. **Token counts are not billing.** Prompt caching can discount repeated
   definitions, but the context still carries them, and cached tokens are not
   free.

## Correctness

The benchmark fails if:

- the filesystem script does not report the expected non-empty line count for
  each file;
- the GitHub script does not mention one of the repositories returned by the
  direct search;
- any upstream connection fails (except GitHub, which is skipped when auth or
  the wrapper is unavailable).

## Caveats

- One machine, one network, three runs. GitHub latency varies with the API and
  the network.
- The tasks are small but representative of the two shapes that matter: local
  file reads and network-bound multi-call reports.
- Token counts use `o200k_base` as an approximation; another model tokenizer
  will produce different absolute numbers.
- The direct flow model assumes the client re-sends tool definitions on every
  request, which is what most MCP clients do. Prompt caching changes the bill,
  not the token count.
- Results depend on the exact server versions and their descriptions; rerun on
  your own catalog before quoting a percentage.
