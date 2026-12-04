package cli

import (
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/aoagents/agent-orchestrator/backend/internal/adapters/agent/agy"
	"github.com/aoagents/agent-orchestrator/backend/internal/adapters/agytaskmcp"
)

func newAgyHeadlessMCPCommand() *cobra.Command {
	var cfg agy.HeadlessConfig
	var executable string
	cmd := &cobra.Command{
		Use:          "agy-headless-mcp --cwd <path> --use-cli-permissions",
		Short:        "Serve the local Antigravity CLI task tool over stdio MCP",
		Long:         "Serve one Antigravity CLI task tool to a trusted local MCP host. The host fixes its working directory and opts into the installed CLI's current login and tool policy. There is no interactive approval prompt or network listener.",
		Args:         noArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if !cfg.UseCLIPermissions {
				return usageError{errors.New("agy-headless-mcp requires --use-cli-permissions")}
			}
			if cfg.Timeout < time.Second || cfg.Timeout > agy.MaxHeadlessTimeout {
				return usageError{fmt.Errorf("--timeout must be between one second and %s", agy.MaxHeadlessTimeout)}
			}
			if cmd.Flags().Changed("model") && !agy.ValidHeadlessModelSlug(cfg.Model) {
				return usageError{errors.New("--model must be a valid Antigravity model slug")}
			}
			if cfg.WorkspacePath == "" {
				return usageError{errors.New("agy-headless-mcp requires a working directory")}
			}
			workspace, err := filepath.Abs(cfg.WorkspacePath)
			if err != nil {
				return errors.New("could not resolve the Antigravity MCP working directory")
			}
			info, err := os.Stat(workspace)
			if err != nil || !info.IsDir() {
				return errors.New("the Antigravity MCP working directory does not exist or is not a directory")
			}
			cfg.WorkspacePath = workspace
			if cmd.Flags().Changed("agy-executable") {
				pinned, err := agy.PinHeadlessExecutable(executable)
				if err != nil {
					return usageError{fmt.Errorf("--agy-executable: %w", err)}
				}
				cfg.PinnedExecutable = pinned
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			return agytaskmcp.Serve(ctx, cfg)
		},
	}
	cmd.Flags().StringVar(&cfg.WorkspacePath, "cwd", "", "Fixed working directory for Antigravity CLI")
	cmd.Flags().StringVar(&cfg.Model, "model", "", "Fixed Antigravity model slug; fail if the CLI reports a different model")
	cmd.Flags().StringVar(&executable, "agy-executable", "", "Canonical absolute path to the native Antigravity CLI; never search for a fallback")
	cmd.Flags().BoolVar(&cfg.UseCLIPermissions, "use-cli-permissions", false, "Use current Antigravity CLI permissions without interactive approval")
	cmd.Flags().DurationVar(&cfg.Timeout, "timeout", agy.DefaultHeadlessTimeout, "Maximum time per task")
	return cmd
}
