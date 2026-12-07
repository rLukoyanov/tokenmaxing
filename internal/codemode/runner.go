package codemode

import (
	"bufio"
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

//go:embed bootstrap.ts
var bootstrapSource string

const (
	defaultTimeout        = 30 * time.Second
	maxTimeout            = 120 * time.Second
	defaultMaxOutputBytes = 64 << 10
	defaultMaxCodeBytes   = 256 << 10
	maxProtocolLine       = 1 << 20
	maxCallsPerRun        = 100
	stderrLimit           = 32 << 10
	errorLimit            = 4 << 10
	protocolMarker        = "__TOKENMAXING__ "
)

// forbiddenCode lists constructs that could load modules or reach the host.
// Deno permissions are the real boundary; this keeps accidental escapes out
// of the protocol.
var forbiddenCode = []string{
	"import(",
	"import (",
	"import.meta",
	"require(",
	"Deno.",
	"globalThis.Deno",
}

// ErrDenoNotFound reports that the deno executable could not be resolved.
var ErrDenoNotFound = errors.New("deno executable not found")

// Bridge dispatches a call from sandboxed code to an upstream MCP server.
type Bridge interface {
	Call(ctx context.Context, server, tool string, args map[string]any) (*mcp.CallToolResult, error)
}

// Runner executes JavaScript/TypeScript in a disposable Deno process.
type Runner struct {
	// DenoPath is the deno executable; empty means "deno" from PATH.
	DenoPath string
	// Timeout bounds a run when the context has no deadline.
	Timeout time.Duration
	// MaxOutputBytes caps collected console output.
	MaxOutputBytes int
	// MaxCodeBytes caps the size of the submitted script.
	MaxCodeBytes int
	// AllowedHosts are the only host:port pairs the sandbox may reach. They
	// come from configured HTTP upstream MCP servers. Empty means no network
	// at all.
	AllowedHosts []string
}

// Output is the result of one sandboxed run.
type Output struct {
	// Text is everything the script wrote through console.*.
	Text string
	// Error is the script's uncaught error, if any.
	Error string
	// TimedOut reports that the run was killed at the deadline.
	TimedOut bool
}

// LookPath resolves the deno executable and returns a helpful error when it is
// missing.
func LookPath(denoPath string) (string, error) {
	if strings.TrimSpace(denoPath) == "" {
		denoPath = "deno"
	}
	path, err := exec.LookPath(denoPath)
	if err != nil {
		return "", fmt.Errorf("%w: %v (install Deno from https://deno.com or set denoPath/--deno)", ErrDenoNotFound, err)
	}
	return path, nil
}

// Run writes the script to a temporary module, starts Deno with every
// permission denied, and services upstream calls until the script finishes or
// the deadline passes.
func (r *Runner) Run(ctx context.Context, code string, tools map[string][]string, bridge Bridge) (Output, error) {
	if limit := r.maxCode(); len(code) > limit {
		return Output{}, fmt.Errorf("code is %d bytes, limit is %d", len(code), limit)
	}
	for _, token := range forbiddenCode {
		if strings.Contains(code, token) {
			return Output{Error: fmt.Sprintf("sandbox: %q is not allowed in code; call tools through servers[...] instead", token)}, nil
		}
	}
	deno, err := LookPath(r.DenoPath)
	if err != nil {
		return Output{}, err
	}

	dir, err := os.MkdirTemp("", "tokenmaxing-code-*")
	if err != nil {
		return Output{}, fmt.Errorf("create sandbox directory: %w", err)
	}
	defer func() { _ = os.RemoveAll(dir) }()

	script, err := renderScript(code, tools, r.maxOutput())
	if err != nil {
		return Output{}, err
	}
	mainPath := filepath.Join(dir, "main.ts")
	if err := os.WriteFile(mainPath, []byte(script), 0o600); err != nil {
		return Output{}, fmt.Errorf("write script: %w", err)
	}

	runCtx := ctx
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		runCtx, cancel = context.WithTimeout(ctx, r.timeout())
		defer cancel()
	}

	cmd := exec.CommandContext(runCtx, deno, sandboxArgs(mainPath, r.AllowedHosts)...)
	cmd.Dir = dir
	cmd.Env = sandboxEnv(dir)
	cmd.WaitDelay = 2 * time.Second

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return Output{}, fmt.Errorf("open sandbox stdin: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return Output{}, fmt.Errorf("open sandbox stdout: %w", err)
	}
	var stderr limitedBuffer
	stderr.limit = stderrLimit
	cmd.Stderr = &stderr

	if err := cmd.Start(); err != nil {
		return Output{}, fmt.Errorf("start deno: %w", err)
	}

	writer := &responseWriter{encoder: json.NewEncoder(stdin), stdin: stdin}
	defer writer.close()

	var output outputBuffer
	output.limit = r.maxOutput()

	var (
		done      bool
		scriptErr string
		calls     atomic.Int64
	)
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 64<<10), maxProtocolLine)
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, protocolMarker) {
			continue
		}
		var msg childMessage
		if err := json.Unmarshal([]byte(line[len(protocolMarker):]), &msg); err != nil {
			continue
		}
		switch msg.Type {
		case "log":
			output.add(msg.Text)
		case "call":
			if calls.Add(1) > maxCallsPerRun {
				writer.write(parentMessage{
					Type:  "result",
					ID:    msg.ID,
					Error: fmt.Sprintf("call limit of %d exceeded", maxCallsPerRun),
				})
				continue
			}
			go handleCall(runCtx, msg, bridge, writer)
		case "done":
			done = true
			if msg.OK == nil || !*msg.OK {
				scriptErr = strings.TrimSpace(msg.Error)
				if msg.Stack != "" {
					scriptErr += "\n" + msg.Stack
				}
				scriptErr = trimTo(scriptErr, errorLimit)
			}
		}
		if done {
			break
		}
	}
	scanErr := scanner.Err()

	_ = stdin.Close()
	waitErr := waitWithGrace(cmd, 2*time.Second)
	timedOut := errors.Is(runCtx.Err(), context.DeadlineExceeded)

	if done {
		return Output{Text: output.String(), Error: scriptErr}, nil
	}
	if timedOut {
		return Output{Text: output.String(), TimedOut: true}, nil
	}
	if scanErr != nil {
		return Output{Text: output.String()}, fmt.Errorf("read sandbox output: %w", scanErr)
	}

	detail := strings.TrimSpace(stderr.String())
	if detail == "" && waitErr != nil {
		detail = waitErr.Error()
	}
	if detail == "" {
		detail = "sandbox exited without reporting a result"
	}
	return Output{Text: output.String()}, fmt.Errorf("sandbox failed: %s", trimTo(detail, errorLimit))
}

// renderScript fills the embedded bootstrap. User code is inserted last so
// placeholder-looking text inside it is never rewritten.
func renderScript(code string, tools map[string][]string, maxLogBytes int) (string, error) {
	manifest, err := json.Marshal(tools)
	if err != nil {
		return "", fmt.Errorf("encode tool manifest: %w", err)
	}
	nonce, err := randomHex(8)
	if err != nil {
		return "", fmt.Errorf("generate sandbox nonce: %w", err)
	}

	script := strings.ReplaceAll(bootstrapSource, "__TOKENMAXING_RUNNER__", "__tokenmaxing_run_"+nonce)
	script = strings.ReplaceAll(script, "__TOKENMAXING_MANIFEST__", string(manifest))
	script = strings.ReplaceAll(script, "__TOKENMAXING_MAX_LOG_BYTES__", strconv.Itoa(maxLogBytes))
	script = strings.Replace(script, "__TOKENMAXING_USER_CODE__", code, 1)
	return script, nil
}

func randomHex(size int) (string, error) {
	buf := make([]byte, size)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func handleCall(ctx context.Context, msg childMessage, bridge Bridge, writer *responseWriter) {
	if msg.Server == "" || msg.Tool == "" {
		writer.write(parentMessage{Type: "result", ID: msg.ID, Error: "call is missing server or tool"})
		return
	}
	if bridge == nil {
		writer.write(parentMessage{Type: "result", ID: msg.ID, Error: "no upstream connections configured"})
		return
	}
	args := make(map[string]any)
	if len(msg.Arguments) > 0 {
		if err := json.Unmarshal(msg.Arguments, &args); err != nil || args == nil {
			writer.write(parentMessage{
				Type:  "result",
				ID:    msg.ID,
				Error: "arguments must be a JSON object",
			})
			return
		}
	}
	result, err := bridge.Call(ctx, msg.Server, msg.Tool, args)
	if err != nil {
		writer.write(parentMessage{Type: "result", ID: msg.ID, Error: err.Error()})
		return
	}
	writer.write(parentMessage{Type: "result", ID: msg.ID, OK: true, Result: resultForJS(result)})
}

func (r *Runner) timeout() time.Duration {
	if r.Timeout <= 0 {
		return defaultTimeout
	}
	if r.Timeout > maxTimeout {
		return maxTimeout
	}
	return r.Timeout
}

func (r *Runner) maxOutput() int {
	if r.MaxOutputBytes <= 0 {
		return defaultMaxOutputBytes
	}
	return r.MaxOutputBytes
}

func (r *Runner) maxCode() int {
	if r.MaxCodeBytes <= 0 {
		return defaultMaxCodeBytes
	}
	return r.MaxCodeBytes
}

// sandboxArgs runs the script with every capability explicitly denied. The
// deny flags are redundant with Deno's default-deny model on purpose: they make
// the sandbox policy visible in the process table and protect against a future
// change that accidentally adds an allow flag.
//
// Network access is host-scoped: if allowedHosts is non-empty (configured HTTP
// MCP servers), Deno gets --allow-net for exactly those host:port pairs and
// nothing else. With no HTTP upstreams the sandbox has no sockets at all.
// MCP calls still go through the stdio bridge in bootstrap.ts; the allowlist
// exists for scripts that need to talk to the same HTTP host directly.
func sandboxArgs(mainPath string, allowedHosts []string) []string {
	hosts := sanitizeAllowedHosts(allowedHosts)
	args := []string{
		"run",
		"--no-prompt",
		"--no-config",
		"--no-lock",
		"--no-npm",
		"--cached-only",
	}
	if len(hosts) > 0 {
		args = append(args, "--allow-net="+strings.Join(hosts, ","))
	} else {
		args = append(args, "--deny-net")
	}
	args = append(args,
		"--deny-read",
		"--deny-write",
		"--deny-env",
		"--deny-run",
		"--deny-sys",
		"--deny-ffi",
		"--quiet",
		mainPath,
	)
	return args
}

func sanitizeAllowedHosts(hosts []string) []string {
	seen := make(map[string]bool, len(hosts))
	out := make([]string, 0, len(hosts))
	for _, host := range hosts {
		host = strings.TrimSpace(host)
		if host == "" || strings.ContainsAny(host, ", \t\n") {
			continue
		}
		if seen[host] {
			continue
		}
		seen[host] = true
		out = append(out, host)
	}
	sort.Strings(out)
	return out
}

// sandboxEnv gives Deno a minimal environment: no upstream secrets, an
// isolated cache, and no update checks.
func sandboxEnv(dir string) []string {
	env := []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + dir,
		"DENO_DIR=" + filepath.Join(dir, "deno"),
		"DENO_NO_UPDATE_CHECK=1",
		"NO_COLOR=1",
	}
	if tmp := os.Getenv("TMPDIR"); tmp != "" {
		env = append(env, "TMPDIR="+tmp)
	}
	return env
}

// waitWithGrace waits for cmd, killing it if it does not exit in time.
func waitWithGrace(cmd *exec.Cmd, grace time.Duration) error {
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		return err
	case <-time.After(grace):
		_ = cmd.Process.Kill()
		return <-done
	}
}

type childMessage struct {
	Type      string          `json:"type"`
	ID        int             `json:"id"`
	Server    string          `json:"server"`
	Tool      string          `json:"tool"`
	Arguments json.RawMessage `json:"arguments"`
	Text      string          `json:"text"`
	OK        *bool           `json:"ok"`
	Error     string          `json:"error"`
	Stack     string          `json:"stack"`
}

type parentMessage struct {
	Type   string      `json:"type"`
	ID     int         `json:"id"`
	OK     bool        `json:"ok"`
	Result *callResult `json:"result,omitempty"`
	Error  string      `json:"error,omitempty"`
}

type callResult struct {
	Text              string `json:"text"`
	StructuredContent any    `json:"structuredContent,omitempty"`
	IsError           bool   `json:"isError,omitempty"`
	Content           any    `json:"content,omitempty"`
}

func resultForJS(result *mcp.CallToolResult) *callResult {
	if result == nil {
		return &callResult{}
	}
	var text strings.Builder
	for _, content := range result.Content {
		if block, ok := content.(*mcp.TextContent); ok {
			if text.Len() > 0 {
				text.WriteByte('\n')
			}
			text.WriteString(block.Text)
		}
	}
	out := &callResult{
		Text:              text.String(),
		StructuredContent: result.StructuredContent,
		IsError:           result.IsError,
	}
	if len(result.Content) > 0 {
		out.Content = result.Content
	}
	return out
}

type responseWriter struct {
	mu      sync.Mutex
	encoder *json.Encoder
	stdin   interface{ Close() error }
	closed  bool
}

func (w *responseWriter) write(msg parentMessage) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return
	}
	if err := w.encoder.Encode(msg); err != nil {
		w.closed = true
	}
}

func (w *responseWriter) close() {
	w.mu.Lock()
	closed := w.closed
	w.closed = true
	w.mu.Unlock()
	if !closed {
		_ = w.stdin.Close()
	}
}

type outputBuffer struct {
	text      strings.Builder
	limit     int
	truncated bool
}

func (o *outputBuffer) add(text string) {
	if o.truncated {
		return
	}
	if o.text.Len() > 0 {
		if o.text.Len()+1 > o.limit {
			o.truncated = true
			return
		}
		o.text.WriteByte('\n')
	}
	remaining := o.limit - o.text.Len()
	if len(text) > remaining {
		o.text.WriteString(text[:remaining])
		o.truncated = true
		return
	}
	o.text.WriteString(text)
}

func (o *outputBuffer) String() string {
	text := strings.ToValidUTF8(o.text.String(), "")
	if o.truncated {
		text += "\n[output truncated]"
	}
	return text
}

type limitedBuffer struct {
	mu    sync.Mutex
	text  strings.Builder
	limit int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	remaining := b.limit - b.text.Len()
	if remaining > 0 {
		if len(p) > remaining {
			b.text.Write(p[:remaining])
		} else {
			b.text.Write(p)
		}
	}
	return len(p), nil
}

func (b *limitedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.text.String()
}

func trimTo(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	return s[:limit] + "\n[truncated]"
}
