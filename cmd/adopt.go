package cmd

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/rLukoyanov/tokenmaxing/internal/config"
	"github.com/rLukoyanov/tokenmaxing/internal/harness"
	"github.com/spf13/cobra"
)

var (
	adoptDryRun bool
	adoptBinary string
)

var adoptCmd = &cobra.Command{
	Use:   "adopt [harness...]",
	Short: "Import MCP servers from other clients and route them through tokenmaxing",
	Long: `Read existing MCP client configurations, copy their upstream servers into the
tokenmaxing configuration, and replace each client's MCP section with a single
tokenmaxing entry.

Supported clients: claude-desktop, claude-code, opencode, cursor, windsurf.

Without arguments every supported client with an existing configuration is
adopted. With arguments only the named clients are considered. Original files
are preserved next to the rewritten file as .bak.

The tokenmaxing binary and config paths written into client configurations are
absolute, because GUI clients often run with a minimal PATH.`,
	Args: cobra.ArbitraryArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		chosen, explicit, err := selectAdapters(args)
		if err != nil {
			return err
		}

		configPath, err := config.ResolvePath(cfgFile)
		if err != nil {
			return err
		}
		configPath, err = filepath.Abs(configPath)
		if err != nil {
			return err
		}

		binary, err := adoptExecutable(adoptBinary)
		if err != nil {
			return err
		}

		cwd, err := os.Getwd()
		if err != nil {
			return err
		}
		env, err := harness.CurrentEnv(cwd)
		if err != nil {
			return err
		}

		report, err := harness.Adopt(harness.Options{
			Binary:     binary,
			ConfigPath: configPath,
			Env:        env,
			Adapters:   chosen,
			Explicit:   explicit,
			DryRun:     adoptDryRun,
		})
		printAdoptReport(cmd.OutOrStdout(), report)
		return err
	},
}

func selectAdapters(args []string) ([]harness.Adapter, bool, error) {
	if len(args) == 0 {
		return harness.All(), false, nil
	}
	chosen := make([]harness.Adapter, 0, len(args))
	seen := make(map[string]bool, len(args))
	for _, name := range args {
		adapter, ok := harness.Lookup(name)
		if !ok {
			return nil, true, fmt.Errorf("unknown harness %q (supported: %s)",
				name, strings.Join(harness.Names(), ", "))
		}
		if seen[adapter.Name()] {
			continue
		}
		seen[adapter.Name()] = true
		chosen = append(chosen, adapter)
	}
	return chosen, true, nil
}

// adoptExecutable resolves the tokenmaxing binary to put into client
// configurations. A binary produced by "go run" lives in a temporary directory
// that disappears, so it is rejected in favor of a tokenmaxing found on PATH.
func adoptExecutable(flag string) (string, error) {
	if strings.TrimSpace(flag) != "" {
		return validateExecutable(flag)
	}

	if exe, err := os.Executable(); err == nil {
		if resolved, err := filepath.EvalSymlinks(exe); err == nil {
			exe = resolved
		}
		if isTokenmaxingBinary(exe) && !underTempDir(exe) {
			return validateExecutable(exe)
		}
	}

	if path, err := exec.LookPath("tokenmaxing"); err == nil {
		return validateExecutable(path)
	}

	return "", errors.New("cannot determine the tokenmaxing binary; pass --binary /absolute/path/to/tokenmaxing")
}

func isTokenmaxingBinary(path string) bool {
	base := strings.TrimSuffix(filepath.Base(path), ".exe")
	return base == "tokenmaxing"
}

func underTempDir(path string) bool {
	tmp := os.TempDir()
	if resolved, err := filepath.EvalSymlinks(tmp); err == nil {
		tmp = resolved
	}
	rel, err := filepath.Rel(tmp, path)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

func validateExecutable(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return "", fmt.Errorf("binary %s: %w", abs, err)
	}
	if info.IsDir() {
		return "", fmt.Errorf("binary %s is a directory", abs)
	}
	if runtime.GOOS != "windows" && info.Mode()&0o111 == 0 {
		return "", fmt.Errorf("binary %s is not executable", abs)
	}
	return abs, nil
}

func printAdoptReport(w io.Writer, report *harness.Report) {
	if report == nil {
		return
	}

	fmt.Fprintf(w, "tokenmaxing config: %s\n", report.ConfigPath)
	for _, imp := range report.Added {
		fmt.Fprintf(w, "  + %s (%s)\n", imp.Name, imp.Harness)
	}
	for _, imp := range report.Existing {
		fmt.Fprintf(w, "  = %s (already configured)\n", imp.Name)
	}
	for _, conflict := range report.Conflicts {
		fmt.Fprintf(w, "  ! %s: kept %s, ignored %s\n",
			conflict.Name, conflict.KeptFrom, conflict.DroppedFrom)
	}
	switch {
	case report.DryRun && len(report.Added) > 0:
		fmt.Fprintf(w, "  would add %d server(s); nothing written\n", len(report.Added))
	case report.ConfigWritten:
		fmt.Fprintf(w, "  wrote %d server(s)\n", len(report.Added))
	case len(report.Existing) > 0:
		fmt.Fprintln(w, "  unchanged")
	}
	fmt.Fprintln(w)

	if len(report.Files) > 0 {
		fmt.Fprintf(w, "client entry: %s serve --config %s\n\n", report.Binary, report.ConfigPath)
	}
	for _, file := range report.Files {
		fmt.Fprintf(w, "%s: %s\n", file.Harness, file.Path)
		switch {
		case file.Skipped:
			fmt.Fprintf(w, "  skipped: %s\n", file.Reason)
		case file.Rewritten:
			fmt.Fprintf(w, "  imported %s\n", strings.Join(file.Imported, ", "))
			fmt.Fprintf(w, "  backed up to %s\n", file.Backup)
			fmt.Fprintln(w, "  now launches tokenmaxing")
		case report.DryRun:
			fmt.Fprintf(w, "  would import %s\n", strings.Join(file.Imported, ", "))
			fmt.Fprintln(w, "  would back up the file and launch tokenmaxing")
		}
	}

	for _, warning := range report.Warnings {
		fmt.Fprintf(w, "warning: %s\n", warning)
	}
	if report.DryRun {
		fmt.Fprintln(w, "\nDry run: no files were changed.")
	}
}

func init() {
	adoptCmd.Flags().BoolVar(&adoptDryRun, "dry-run", false, "show what would change without writing files (default false)")
	adoptCmd.Flags().StringVar(&adoptBinary, "binary", "", "path to the tokenmaxing binary to write into client configs (default: running tokenmaxing, else tokenmaxing on PATH)")
	rootCmd.AddCommand(adoptCmd)
}
