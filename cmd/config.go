package cmd

import (
	"fmt"

	"github.com/rLukoyanov/tokenmaxing/internal/codemode"
	"github.com/rLukoyanov/tokenmaxing/internal/config"
	"github.com/spf13/cobra"
)

var configCmd = &cobra.Command{
	Use:   "config",
	Short: "Work with the configuration file",
}

var configValidateCmd = &cobra.Command{
	Use:   "validate",
	Short: "Validate the configuration file",
	RunE: func(cmd *cobra.Command, args []string) error {
		path, err := config.ResolvePath(cfgFile)
		if err != nil {
			return err
		}
		cfg, err := config.Load(path)
		if err != nil {
			return err
		}
		fmt.Fprintf(cmd.OutOrStdout(), "%s: ok, %d MCP server(s) configured, codeMode=%s\n",
			path, len(cfg.Servers), cfg.CodeMode)
		if cfg.CodeMode.Enabled() {
			if _, err := codemode.LookPath(cfg.Deno()); err != nil {
				fmt.Fprintf(cmd.ErrOrStderr(), "warning: %v\n", err)
			}
		}
		return nil
	},
}

func init() {
	configCmd.AddCommand(configValidateCmd)
	rootCmd.AddCommand(configCmd)
}
