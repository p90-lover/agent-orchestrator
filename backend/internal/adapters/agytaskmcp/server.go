// Package agytaskmcp serves the one-shot Antigravity CLI over local stdio MCP.
package agytaskmcp

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"math"
	"os"
	"strings"
	"sync/atomic"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/aoagents/agent-orchestrator/backend/internal/adapters/agent/agy"
)

const (
	toolName       = "run_agy_task"
	maxPromptBytes = 8 << 10
	maxRequestLine = 64 << 10
	startedMessage = "agy-print started"
	nestingEnv     = "AO_AGY_PRINT_MCP_ACTIVE"
)

type taskInput struct {
	Prompt string `json:"prompt"`
}

type taskOutput struct {
	Transport      string `json:"transport"`
	RunID          string `json:"runId"`
	ConversationID string `json:"conversationId"`
	Status         string `json:"status"`
	Model          string `json:"model,omitempty"`
	Response       string `json:"response"`
}

type runner func(context.Context, agy.HeadlessConfig, func(agy.HeadlessEvent) error) (agy.HeadlessResult, error)

// Serve operates only over the local stdio of the creating MCP host. The host
// fixes the workspace and CLI policy at startup. Requests cannot choose the
// workspace, provider, account, conversation, CLI arguments, or credentials.
func Serve(ctx context.Context, cfg agy.HeadlessConfig) error {
	// Agy can load the shared local MCP configuration. Do not let a CLI
	// started by this dedicated server accidentally start the same tool again.
	// The marker is process-local, inherited by children, and contains no identity.
	if os.Getenv(nestingEnv) == "1" {
		return errors.New("recursive Antigravity CLI task tools are not supported")
	}
	previous, wasSet := os.LookupEnv(nestingEnv)
	if err := os.Setenv(nestingEnv, "1"); err != nil {
		return errors.New("could not set Antigravity CLI task recursion guard")
	}
	defer func() {
		if wasSet {
			_ = os.Setenv(nestingEnv, previous)
		} else {
			_ = os.Unsetenv(nestingEnv)
		}
	}()
	return newServer(ctx, cfg, agy.RunHeadless).Run(ctx, &mcp.StdioTransport{MaxLineLength: maxRequestLine})
}

func newServer(lifetime context.Context, cfg agy.HeadlessConfig, run runner) *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{Name: "ao-agy-headless", Version: "0.1.0"}, &mcp.ServerOptions{
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	var busy atomic.Bool
	mcp.AddTool(server, &mcp.Tool{
		Name:        toolName,
		Description: "Delegate one task to the installed Antigravity CLI. The task can use tools under the host-configured CLI permissions; interactive approval is unavailable.",
		InputSchema: map[string]any{
			"type":                 "object",
			"required":             []string{"prompt"},
			"additionalProperties": false,
			"properties": map[string]any{
				"prompt": map[string]any{
					"type": "string", "minLength": 1, "maxLength": maxPromptBytes,
					"description": "The complete task prompt for Antigravity CLI.",
				},
			},
		},
	}, func(ctx context.Context, req *mcp.CallToolRequest, input taskInput) (*mcp.CallToolResult, taskOutput, error) {
		if strings.TrimSpace(input.Prompt) == "" || len(input.Prompt) > maxPromptBytes || strings.ContainsRune(input.Prompt, 0) {
			return nil, taskOutput{}, errors.New("prompt must contain text, fit in 8192 bytes, and not contain NUL")
		}
		// Treat option-shaped leading tokens as invalid rather than relying on
		// every installed CLI version to consume them as a -p value.
		if strings.HasPrefix(input.Prompt, "-") {
			return nil, taskOutput{}, errors.New("prompt must start with task text rather than a hyphen")
		}
		if err := ctx.Err(); err != nil {
			return nil, taskOutput{}, err
		}
		if !busy.CompareAndSwap(false, true) {
			return nil, taskOutput{}, errors.New("an Antigravity CLI task is already running")
		}
		defer busy.Store(false)
		// The SDK cancels a handler on a client cancellation or disconnect.
		// Also bind the lifetime explicitly: a local signal must stop the
		// process even when the MCP peer leaves its stdin pipe open.
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		stop := context.AfterFunc(lifetime, cancel)
		defer stop()
		if err := lifetime.Err(); err != nil {
			return nil, taskOutput{}, err
		}
		// Deliberately construct the launch config from fixed host settings.
		// Both the model and executable are host pins, never request arguments.
		runCfg := agy.HeadlessConfig{
			WorkspacePath: cfg.WorkspacePath, Timeout: cfg.Timeout,
			UseCLIPermissions: cfg.UseCLIPermissions, Prompt: input.Prompt, Model: cfg.Model,
			PinnedExecutable: cfg.PinnedExecutable,
		}
		var started agy.HeadlessEvent
		result, err := run(ctx, runCfg, func(event agy.HeadlessEvent) error {
			if started.RunID != "" || event.Event != "started" || event.Transport != agy.HeadlessTransport ||
				event.RunID == "" || event.ConversationID == "" || event.Model != cfg.Model {
				return errors.New("Antigravity CLI returned an invalid start marker")
			}
			started = event
			// Only the verified child marker is eligible to start the host
			// badge. A progress notification never carries the task text.
			token := req.Params.GetProgressToken()
			emit := func() {
				_ = req.Session.NotifyProgress(ctx, &mcp.ProgressNotificationParams{
					ProgressToken: token, Progress: 1, Message: startedMessage,
				})
			}
			switch token := token.(type) {
			case string:
				emit()
			case float64:
				if token == math.Trunc(token) {
					emit()
				}
			}
			return nil
		})
		// A late success must not win over an observed MCP cancellation.
		if ctx.Err() != nil || lifetime.Err() != nil {
			return nil, taskOutput{}, errors.Join(ctx.Err(), lifetime.Err())
		}
		if errors.Is(err, agy.ErrHeadlessModelMismatch) {
			return nil, taskOutput{}, agy.ErrHeadlessModelMismatch
		}
		if errors.Is(err, agy.ErrHeadlessExecutableUnavailable) {
			return nil, taskOutput{}, agy.ErrHeadlessExecutableUnavailable
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, taskOutput{}, errors.New("Antigravity CLI task timed out")
		}
		if err != nil || result.Status != "SUCCESS" {
			// CLI diagnostics can contain user or workspace data, and must
			// not be returned to the calling model or stored in protocol logs.
			return nil, taskOutput{}, errors.New("Antigravity CLI failed; check its installation, active sign-in, and tool policy")
		}
		if started.RunID == "" || result.Event != "result" || result.Transport != started.Transport ||
			result.RunID != started.RunID || result.ConversationID != started.ConversationID || result.Model != started.Model {
			return nil, taskOutput{}, errors.New("Antigravity CLI returned an uncorrelated result")
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: result.Response}}}, taskOutput{
			Transport: result.Transport, RunID: result.RunID, ConversationID: result.ConversationID,
			Status: result.Status, Model: result.Model, Response: result.Response,
		}, nil
	})
	return server
}
