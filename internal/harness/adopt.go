package harness

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/rLukoyanov/tokenmaxing/internal/config"
)

// Options controls an adoption run.
type Options struct {
	// Binary is the absolute path to the tokenmaxing executable that client
	// configurations should launch.
	Binary string
	// ConfigPath is the absolute path to the tokenmaxing configuration file.
	ConfigPath string
	// Env locates client configuration files.
	Env Env
	// Adapters limits the run to specific clients. Empty means all.
	Adapters []Adapter
	// Explicit reports that Adapters were named by the user, so a client
	// without a configuration file is an error rather than something to skip.
	Explicit bool
	// DryRun computes the plan without writing anything.
	DryRun bool
}

// Import identifies a server that was imported into the tokenmaxing config.
type Import struct {
	Name    string
	Harness string
	Path    string
}

// Conflict records a server that was found in more than one place.
type Conflict struct {
	Name        string
	KeptFrom    string
	DroppedFrom string
}

// FileReport describes what happened to one client configuration file.
type FileReport struct {
	Harness   string
	Path      string
	Imported  []string
	Skipped   bool
	Reason    string
	Backup    string
	Rewritten bool
}

// Report is the outcome of an adoption run.
type Report struct {
	DryRun        bool
	Binary        string
	ConfigPath    string
	ConfigExisted bool
	ConfigWritten bool
	Added         []Import
	Existing      []Import
	Conflicts     []Conflict
	Files         []FileReport
	Warnings      []string
}

// Adopt imports MCP servers from client configurations and rewrites those
// configurations to launch tokenmaxing.
//
// The tokenmaxing configuration is written before any client file is touched,
// so a failure while rewriting a client cannot leave it pointing at a config
// that does not exist.
func Adopt(opts Options) (*Report, error) {
	if opts.Binary == "" {
		return nil, errors.New("binary path is required")
	}
	if opts.ConfigPath == "" {
		return nil, errors.New("config path is required")
	}

	chosen := opts.Adapters
	if len(chosen) == 0 {
		chosen = All()
	}
	chosen = uniqueAdapters(chosen)

	report := &Report{
		DryRun:     opts.DryRun,
		Binary:     opts.Binary,
		ConfigPath: opts.ConfigPath,
	}

	type candidate struct {
		adapter     Adapter
		path        string
		data        []byte
		doc         *document
		reportIndex int
	}
	var candidates []candidate

	type serverEntry struct {
		name   string
		server config.Server
	}

	var imports []Import
	servers := make(map[string]config.Server)
	sources := make(map[string]Import)

	for _, adapter := range chosen {
		paths := existingPaths(adapter, opts.Env)
		if len(paths) == 0 {
			if opts.Explicit {
				return report, fmt.Errorf("no %s configuration found (looked in %s)",
					adapter.Title(), joinOr(adapter.Paths(opts.Env), "none"))
			}
			continue
		}

		for _, path := range paths {
			data, err := os.ReadFile(path)
			if err != nil {
				return report, fmt.Errorf("%s: %w", path, err)
			}
			doc, err := parseDocument(data)
			if err != nil {
				return report, fmt.Errorf("%s: %w", path, err)
			}

			entries, present, err := doc.section(adapter.Section())
			if err != nil {
				return report, fmt.Errorf("%s: %w", path, err)
			}
			fileReport := FileReport{Harness: adapter.Title(), Path: path}
			if !present {
				fileReport.Skipped = true
				fileReport.Reason = fmt.Sprintf("no %q section", adapter.Section())
				report.Files = append(report.Files, fileReport)
				continue
			}

			// Decode the whole section before importing anything from it.
			// A malformed entry leaves the file untouched instead of
			// dropping servers that tokenmaxing cannot represent.
			var (
				names       []string
				fileServers []serverEntry
				fileErr     error
			)
			for _, name := range sortedKeys(entries) {
				if name == "tokenmaxing" {
					continue
				}
				server, include, err := adapter.Decode(entries[name])
				if err != nil {
					fileErr = fmt.Errorf("server %q: %w", name, err)
					break
				}
				if !include {
					continue
				}
				names = append(names, name)
				fileServers = append(fileServers, serverEntry{name: name, server: server})
			}
			if fileErr != nil {
				fileReport.Skipped = true
				fileReport.Reason = fileErr.Error()
				report.Warnings = append(report.Warnings,
					fmt.Sprintf("%s: skipped: %v", path, fileErr))
				report.Files = append(report.Files, fileReport)
				continue
			}
			if len(names) == 0 {
				fileReport.Skipped = true
				fileReport.Reason = "no upstream MCP servers"
				report.Files = append(report.Files, fileReport)
				continue
			}

			for _, fsrv := range fileServers {
				imp := Import{Name: fsrv.name, Harness: adapter.Title(), Path: path}
				if previous, ok := sources[fsrv.name]; ok {
					if !sameServer(servers[fsrv.name], fsrv.server) {
						report.Conflicts = append(report.Conflicts, Conflict{
							Name:        fsrv.name,
							KeptFrom:    sourceLabel(previous),
							DroppedFrom: sourceLabel(imp),
						})
					}
					continue
				}
				sources[fsrv.name] = imp
				servers[fsrv.name] = fsrv.server
				imports = append(imports, imp)
			}

			fileReport.Imported = names
			report.Files = append(report.Files, fileReport)
			candidates = append(candidates, candidate{
				adapter:     adapter,
				path:        path,
				data:        data,
				doc:         doc,
				reportIndex: len(report.Files) - 1,
			})
		}
	}

	if len(imports) == 0 {
		return report, errors.New("nothing to adopt: no upstream MCP servers found in the selected configurations")
	}

	cfg, existed, err := loadOrNew(opts.ConfigPath)
	if err != nil {
		return report, err
	}
	report.ConfigExisted = existed
	if cfg.Servers == nil {
		cfg.Servers = make(map[string]config.Server)
	}

	for _, imp := range imports {
		server := servers[imp.Name]
		if existing, ok := cfg.Servers[imp.Name]; ok {
			if sameServer(existing, server) {
				report.Existing = append(report.Existing, imp)
			} else {
				report.Conflicts = append(report.Conflicts, Conflict{
					Name:        imp.Name,
					KeptFrom:    "existing tokenmaxing config",
					DroppedFrom: sourceLabel(imp),
				})
			}
			continue
		}
		cfg.Servers[imp.Name] = server
		report.Added = append(report.Added, imp)
	}

	if err := cfg.Validate(); err != nil {
		return report, fmt.Errorf("merged configuration is invalid: %w", err)
	}

	for _, imp := range report.Added {
		if warning := commandWarning(imp.Name, cfg.Servers[imp.Name]); warning != "" {
			report.Warnings = append(report.Warnings, warning)
		}
	}

	if len(report.Added) > 0 && !opts.DryRun {
		data, err := encodeConfig(cfg)
		if err != nil {
			return report, err
		}
		if err := writeFileAtomic(opts.ConfigPath, data, 0o600); err != nil {
			return report, fmt.Errorf("write %s: %w", opts.ConfigPath, err)
		}
		report.ConfigWritten = true
	}

	// The tokenmaxing config is on disk, so client files can safely point to
	// it. Each client is backed up before it is rewritten.
	for _, c := range candidates {
		fileReport := &report.Files[c.reportIndex]
		if opts.DryRun {
			continue
		}

		entry, err := c.adapter.Encode(opts.Binary, opts.ConfigPath)
		if err != nil {
			return report, fmt.Errorf("%s: %w", c.path, err)
		}
		section, err := encodeSection(entry, c.doc.indentUnit)
		if err != nil {
			return report, fmt.Errorf("%s: %w", c.path, err)
		}
		updated := c.doc.replace(c.adapter.Section(), section)

		mode := fs.FileMode(0o600)
		if info, err := os.Stat(c.path); err == nil {
			mode = info.Mode().Perm()
		}
		backup, err := makeBackup(c.path, c.data, mode)
		if err != nil {
			return report, fmt.Errorf("back up %s: %w", c.path, err)
		}
		fileReport.Backup = backup

		if err := writeFileAtomic(c.path, updated, mode); err != nil {
			return report, fmt.Errorf("rewrite %s: %w", c.path, err)
		}
		fileReport.Rewritten = true
	}

	return report, nil
}

// configServer is an alias so this file can keep using a short type name.
type configServer = config.Server

func uniqueAdapters(in []Adapter) []Adapter {
	seen := make(map[string]bool, len(in))
	out := make([]Adapter, 0, len(in))
	for _, adapter := range in {
		if adapter == nil || seen[adapter.Name()] {
			continue
		}
		seen[adapter.Name()] = true
		out = append(out, adapter)
	}
	return out
}

func existingPaths(adapter Adapter, env Env) []string {
	var paths []string
	for _, path := range adapter.Paths(env) {
		if path == "" {
			continue
		}
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
			paths = append(paths, path)
		}
	}
	return paths
}

func loadOrNew(path string) (*config.Config, bool, error) {
	if _, err := os.Stat(path); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return &config.Config{Servers: make(map[string]config.Server)}, false, nil
		}
		return nil, false, err
	}
	cfg, err := config.Load(path)
	if err != nil {
		return nil, false, err
	}
	return cfg, true, nil
}

func encodeConfig(cfg *config.Config) ([]byte, error) {
	data, err := marshalIndent(cfg, "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

func encodeSection(entry json.RawMessage, indent string) ([]byte, error) {
	return marshalIndent(map[string]json.RawMessage{"tokenmaxing": entry}, indent)
}

func marshalIndent(v any, indent string) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", indent)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

func sameServer(a, b config.Server) bool {
	left, err := json.Marshal(a)
	if err != nil {
		return false
	}
	right, err := json.Marshal(b)
	if err != nil {
		return false
	}
	return bytes.Equal(left, right)
}

func sourceLabel(imp Import) string {
	return fmt.Sprintf("%s (%s)", imp.Harness, imp.Path)
}

func commandWarning(name string, server config.Server) string {
	kind, err := server.Transport()
	if err != nil || kind != config.TransportStdio {
		return ""
	}
	if _, err := exec.LookPath(server.Command); err != nil {
		return fmt.Sprintf("server %q: command %q was not found; tokenmaxing will fail to start it until the command is available", name, server.Command)
	}
	return ""
}

func joinOr(values []string, fallback string) string {
	if len(values) == 0 {
		return fallback
	}
	out := values[0]
	for _, v := range values[1:] {
		out += ", " + v
	}
	return out
}

func writeFileAtomic(path string, data []byte, mode fs.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}

	tmp, err := os.CreateTemp(dir, ".tokenmaxing-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}()

	if err := tmp.Chmod(mode); err != nil {
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}

func makeBackup(path string, data []byte, mode fs.FileMode) (string, error) {
	// Backups may contain credentials; never make them group- or
	// world-readable even when the original file was.
	mode &= 0o600
	if mode == 0 {
		mode = 0o600
	}
	for i := 0; i < 1000; i++ {
		candidate := path + ".bak"
		if i > 0 {
			candidate = fmt.Sprintf("%s.bak.%d", path, i)
		}
		_, err := os.Stat(candidate)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			if err := os.WriteFile(candidate, data, mode); err != nil {
				return "", err
			}
			if err := os.Chmod(candidate, mode); err != nil {
				return "", err
			}
			return candidate, nil
		case err != nil:
			return "", err
		}
	}
	return "", errors.New("too many backup files")
}
