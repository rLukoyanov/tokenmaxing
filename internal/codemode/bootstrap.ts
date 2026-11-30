// tokenmaxing code-mode bootstrap. The Go proxy replaces the manifest, the
// runner name and the user-code placeholder before starting Deno. User code is
// inserted inside the async arrow at the bottom, so it runs in its own lexical
// scope: it cannot reach the bootstrap's stdin/stdout references, only the
// global `servers` object.

const __TOKENMAXING_RUNNER__ = (function () {
  const SERVER_TOOLS: Record<string, string[]> = __TOKENMAXING_MANIFEST__;
  const MARKER = "__TOKENMAXING__ ";

  const deno = Deno;
  const stdin = Deno.stdin;
  const stdout = Deno.stdout;
  const encoder = new TextEncoder();
  const decoder = new TextDecoder();

  let nextId = 1;
  let writeChain: Promise<void> = Promise.resolve();
  let logBytes = 0;
  const maxLogBytes = __TOKENMAXING_MAX_LOG_BYTES__;
  let truncated = false;
  const pending = new Map<number, { resolve: (value: unknown) => void; reject: (error: Error) => void }>();

  function send(message: unknown): Promise<void> {
    const line = MARKER + JSON.stringify(message) + "\n";
    const chunk = encoder.encode(line);
    writeChain = writeChain.then(() => stdout.write(chunk)).then(() => {});
    return writeChain;
  }

  function addLog(text: string): void {
    if (truncated) return;
    logBytes += text.length;
    if (logBytes > maxLogBytes) {
      truncated = true;
      void send({ type: "log", text: "[output truncated]" });
      return;
    }
    void send({ type: "log", text });
  }

  function format(value: unknown): string {
    if (typeof value === "string") return value;
    try {
      return JSON.stringify(value);
    } catch {
      return String(value);
    }
  }

  for (const level of ["log", "info", "debug", "warn", "error"] as const) {
    (console as unknown as Record<string, (...args: unknown[]) => void>)[level] = (...args: unknown[]) => {
      addLog(args.map(format).join(" "));
    };
  }

  type ToolFunction = (args?: unknown) => Promise<unknown>;

  function call(server: string, tool: string, args: unknown): Promise<unknown> {
    const id = nextId++;
    return new Promise((resolve, reject) => {
      pending.set(id, { resolve, reject });
      void send({ type: "call", id, server, tool, arguments: args ?? {} });
    });
  }

  const servers: Record<string, Record<string, ToolFunction>> = {};
  for (const server of Object.keys(SERVER_TOOLS)) {
    const tools: Record<string, ToolFunction> = {};
    for (const tool of SERVER_TOOLS[server]) {
      tools[tool] = (args?: unknown) => call(server, tool, args);
    }
    servers[server] = tools;
  }
  Object.defineProperty(globalThis, "servers", {
    value: servers,
    writable: false,
    enumerable: true,
    configurable: false,
  });

  function handleLine(line: string): void {
    // Responses from the proxy arrive on stdin, which user code cannot write.
    let message: any;
    try {
      message = JSON.parse(line);
    } catch {
      return;
    }
    if (!message || message.type !== "result") return;
    const entry = pending.get(message.id);
    if (!entry) return;
    pending.delete(message.id);
    if (message.ok) {
      entry.resolve(message.result);
    } else {
      entry.reject(new Error(String(message.error ?? "upstream call failed")));
    }
  }

  async function readLoop(): Promise<void> {
    const buffer = new Uint8Array(64 * 1024);
    let buffered = "";
    while (true) {
      const n = await stdin.read(buffer);
      if (n === null) return;
      buffered += decoder.decode(buffer.subarray(0, n), { stream: true });
      let newline = buffered.indexOf("\n");
      while (newline >= 0) {
        const line = buffered.slice(0, newline).trim();
        buffered = buffered.slice(newline + 1);
        if (line) handleLine(line);
        newline = buffered.indexOf("\n");
      }
    }
  }

  void readLoop();

  // Hide the host APIs from user code. The bootstrap keeps its own references.
  // If the property cannot be hidden, Deno permissions still deny network,
  // filesystem writes, environment access and subprocesses.
  try {
    Object.defineProperty(globalThis, "Deno", { value: undefined, configurable: true });
  } catch {
    try {
      delete (globalThis as any).Deno;
    } catch {
      try {
        (globalThis as any).Deno = undefined;
      } catch {
        // Leave it; the permission boundary is the real protection.
      }
    }
  }

  // Dynamic code generation is not needed and would bypass the source
  // preflight. Disable it before user code runs.
  try {
    Object.defineProperty(globalThis, "eval", {
      value: () => {
        throw new Error("eval is disabled in the tokenmaxing sandbox");
      },
      writable: false,
      configurable: false,
    });
    Object.defineProperty(globalThis, "Function", {
      value: function () {
        throw new Error("Function is disabled in the tokenmaxing sandbox");
      },
      writable: false,
      configurable: false,
    });
  } catch {
    // If the globals cannot be redefined, permissions remain the boundary.
  }

  return async function (user: () => Promise<unknown>): Promise<void> {
    try {
      await user();
      await send({ type: "done", ok: true });
      deno.exit(0);
    } catch (error) {
      const value = error as { message?: unknown; stack?: unknown };
      await send({
        type: "done",
        ok: false,
        error: String(value?.message ?? value),
        stack: String(value?.stack ?? ""),
      });
      deno.exit(1);
    }
  };
})();

await __TOKENMAXING_RUNNER__(async () => {
__TOKENMAXING_USER_CODE__
});
