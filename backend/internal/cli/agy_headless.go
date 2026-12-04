package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/aoagents/agent-orchestrator/backend/internal/adapters/agent/agy"
)

type runAgyHeadless func(context.Context, agy.HeadlessConfig, func(agy.HeadlessEvent) error) (agy.HeadlessResult, error)

// This standalone local CLI wrapper does not create a daemon session or run
// an AO terminal: it invokes the user's configured Antigravity CLI once.
func newAgyHeadlessCommand(run runAgyHeadless) *cobra.Command {
	var cfg agy.HeadlessConfig
	var jsonOutput bool
	cmd := &cobra.Command{
		Use:   "agy-headless --prompt <text> --use-cli-permissions",
		Short: "Run one prompt through the installed Antigravity CLI print mode",
		Long:  "Run one local Antigravity CLI prompt with agy -p. Uses your existing Antigravity login and tool settings. There are no AO approval prompts. The CLI may skip tools that require approval, even when the answer succeeds.",
		Args:  noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if !cfg.UseCLIPermissions {
				return usageError{errors.New("agy-headless requires --use-cli-permissions; use Antigravity ACP Chat for approval prompts")}
			}
			if cfg.Timeout < time.Second || cfg.Timeout > agy.MaxHeadlessTimeout {
				return usageError{fmt.Errorf("--timeout must be between one second and %s", agy.MaxHeadlessTimeout)}
			}
			workDir, err := filepath.Abs(cfg.WorkspacePath)
			if err != nil {
				return fmt.Errorf("resolve agy-headless working directory: %w", err)
			}
			runCtx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			runCfg := cfg
			runCfg.WorkspacePath = workDir
			out := json.NewEncoder(cmd.OutOrStdout())
			result, runErr := run(runCtx, runCfg, func(event agy.HeadlessEvent) error {
				if jsonOutput {
					return out.Encode(event)
				}
				_, err := fmt.Fprintf(cmd.ErrOrStderr(), "Antigravity CLI • agy -p (run %s)\n", event.RunID)
				return err
			})
			if result.Diagnostics != "" {
				if _, err := fmt.Fprintln(cmd.ErrOrStderr(), result.Diagnostics); err != nil {
					return errors.Join(runErr, err)
				}
			}
			if jsonOutput {
				return errors.Join(runErr, out.Encode(result))
			}
			if runErr != nil {
				return runErr
			}
			_, err = io.WriteString(cmd.OutOrStdout(), result.Response)
			return err
		},
	}
	flags := cmd.Flags()
	flags.StringVar(&cfg.Prompt, "prompt", "", "Prompt passed to the Antigravity CLI")
	flags.StringVar(&cfg.WorkspacePath, "cwd", ".", "Working directory for the local CLI")
	flags.StringVar(&cfg.Model, "model", "", "Antigravity model slug (optional)")
	flags.StringVar(&cfg.Effort, "effort", "", "Model reasoning effort (optional)")
	flags.StringVar(&cfg.ConversationID, "conversation", "", "Resume this exact Antigravity CLI conversation ID")
	flags.DurationVar(&cfg.Timeout, "timeout", agy.DefaultHeadlessTimeout, "Maximum time for the run")
	flags.BoolVar(&cfg.UseCLIPermissions, "use-cli-permissions", false, "Use local Antigravity CLI tool policy without AO approval prompts")
	flags.BoolVar(&jsonOutput, "json", false, "Write AO start and result messages as NDJSON on stdout")
	_ = cmd.MarkFlagRequired("prompt")
	return cmd
}
