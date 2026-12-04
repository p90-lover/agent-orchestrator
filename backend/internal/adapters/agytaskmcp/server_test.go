package agytaskmcp

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/aoagents/agent-orchestrator/backend/internal/adapters/agent/agy"
)

func connect(t *testing.T, model string, run runner) (*mcp.ClientSession, context.Context) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	clientSide, serverSide := mcp.NewInMemoryTransports()
	server := newServer(ctx, agy.HeadlessConfig{
		WorkspacePath: t.TempDir(), UseCLIPermissions: true, Timeout: 2 * time.Second,
		Model: model, ConversationID: "must-not-leak",
	}, run)
	if _, err := server.Connect(ctx, serverSide, nil); err != nil {
		t.Fatal(err)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "fixture-client", Version: "1.0.0"}, nil)
	session, err := client.Connect(ctx, clientSide, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session, ctx
}

func success(start func(agy.HeadlessEvent) error, model ...string) (agy.HeadlessResult, error) {
	e := agy.HeadlessEvent{Event: "started", Transport: agy.HeadlessTransport, RunID: "server-run", ConversationID: "provider-conversation"}
	if len(model) != 0 {
		e.Model = model[0]
	}
	if err := start(e); err != nil {
		return agy.HeadlessResult{}, err
	}
	return agy.HeadlessResult{
		Event: "result", Transport: e.Transport, RunID: e.RunID, ConversationID: e.ConversationID,
		Status: "SUCCESS", Model: e.Model, Response: "Antigravity answer", Diagnostics: "not shared with the MCP caller",
	}, nil
}

func call(ctx context.Context, client *mcp.ClientSession, args map[string]any) (*mcp.CallToolResult, error) {
	return client.CallTool(ctx, &mcp.CallToolParams{Name: toolName, Arguments: args})
}

func TestTaskMCPAdvertisesOneToolAndReturnsCorrelatedResult(t *testing.T) {
	var starts atomic.Int32
	session, ctx := connect(t, "", func(_ context.Context, cfg agy.HeadlessConfig, start func(agy.HeadlessEvent) error) (agy.HeadlessResult, error) {
		starts.Add(1)
		if !cfg.UseCLIPermissions || cfg.Timeout != 2*time.Second || cfg.WorkspacePath == "" ||
			cfg.Prompt != "Implement my task" || cfg.Model != "" || cfg.Effort != "" || cfg.ConversationID != "" {
			return agy.HeadlessResult{}, errors.New("wrong launch config")
		}
		return success(start)
	})
	list, err := session.ListTools(ctx, nil)
	if err != nil || len(list.Tools) != 1 || list.Tools[0].Name != "run_agy_task" {
		t.Fatalf("wrong tool list: %#v, %v", list, err)
	}
	res, err := call(ctx, session, map[string]any{"prompt": "Implement my task"})
	if err != nil || res.IsError || starts.Load() != 1 {
		t.Fatalf("call failed: %+v, %v; starts=%d", res, err, starts.Load())
	}
	meta, _ := res.StructuredContent.(map[string]any)
	content, ok := res.Content[0].(*mcp.TextContent)
	if meta["transport"] != "agy-print" || meta["runId"] != "server-run" || meta["conversationId"] != "provider-conversation" ||
		meta["response"] != "Antigravity answer" || meta["status"] != "SUCCESS" ||
		!ok || content.Text != "Antigravity answer" || len(meta) != 5 {
		t.Fatalf("unexpected result: %+v", res)
	}
}

func TestTaskMCPRejectsUnexpectedFieldsAndInvalidPrompt(t *testing.T) {
	var starts atomic.Int32
	session, ctx := connect(t, "", func(_ context.Context, _ agy.HeadlessConfig, start func(agy.HeadlessEvent) error) (agy.HeadlessResult, error) {
		starts.Add(1)
		return success(start)
	})
	for _, args := range []map[string]any{
		{},
		{"prompt": "  "},
		{"prompt": "--not-a-task"},
		{"prompt": "a\x00b"},
		{"prompt": "test", "cwd": "/elsewhere"},
		{"prompt": "test", "account": "other"},
		{"prompt": "test", "flags": []string{"--dangerously-skip-permissions"}},
		{"prompt": "test", "conversationId": "another"},
		{"prompt": "test", "model": "another"},
		{"prompt": strings.Repeat("a", maxPromptBytes+1)},
		{"prompt": strings.Repeat("字", maxPromptBytes/2)},
	} {
		result, err := call(ctx, session, args)
		if err == nil && !result.IsError {
			t.Fatal("invalid input accepted")
		}
	}
	if got := starts.Load(); got != 0 {
		t.Fatalf("launched %d times on invalid arguments", got)
	}
}

func TestTaskMCPFailureDoesNotRetryOrExposeDiagnostics(t *testing.T) {
	const diagnostic = "test-provider-diagnostic-that-must-not-be-sent"
	var starts atomic.Int32
	session, ctx := connect(t, "", func(_ context.Context, _ agy.HeadlessConfig, start func(agy.HeadlessEvent) error) (agy.HeadlessResult, error) {
		starts.Add(1)
		result, err := success(start)
		if err != nil {
			return result, err
		}
		result.Diagnostics = diagnostic
		return result, errors.New(diagnostic)
	})
	res, err := call(ctx, session, map[string]any{"prompt": "one invocation"})
	if err != nil || !res.IsError || starts.Load() != 1 || res.StructuredContent != nil {
		t.Fatalf("wrong error behavior: %+v, %v; calls=%d", res, err, starts.Load())
	}
	content, _ := res.Content[0].(*mcp.TextContent)
	if content == nil || strings.Contains(content.Text, diagnostic) {
		t.Fatalf("unexpected error content: %+v", content)
	}
}

func TestTaskMCPRejectsUncorrelatedSuccess(t *testing.T) {
	session, ctx := connect(t, "", func(_ context.Context, _ agy.HeadlessConfig, start func(agy.HeadlessEvent) error) (agy.HeadlessResult, error) {
		result, err := success(start)
		result.RunID = "wrong-run"
		return result, err
	})
	result, err := call(ctx, session, map[string]any{"prompt": "one invocation"})
	if err != nil || !result.IsError || result.StructuredContent != nil {
		t.Fatalf("uncorrelated success accepted: %+v, %v", result, err)
	}
}

func TestTaskMCPCancellationAndBusyRejection(t *testing.T) {
	var starts atomic.Int32
	started := make(chan struct{})
	canceledAtRunner := make(chan struct{})
	session, ctx := connect(t, "", func(ctx context.Context, _ agy.HeadlessConfig, start func(agy.HeadlessEvent) error) (agy.HeadlessResult, error) {
		starts.Add(1)
		close(started)
		<-ctx.Done()
		close(canceledAtRunner)
		// Simulate a runner returning a late result that must not reach the caller.
		return success(start)
	})
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		result, err := call(runCtx, session, map[string]any{"prompt": "first"})
		if result != nil {
			err = errors.New("got a result after cancel")
		}
		done <- err
	}()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("runner did not start")
	}
	busy, err := call(ctx, session, map[string]any{"prompt": "second"})
	if err != nil || !busy.IsError {
		t.Fatalf("second call was not rejected: %+v, %v", busy, err)
	}
	cancel()
	select {
	case <-canceledAtRunner:
	case <-ctx.Done():
		t.Fatal("cancellation did not reach runner")
	}
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) || starts.Load() != 1 {
			t.Fatalf("wrong cancellation or extra launch: %v, starts=%d", err, starts.Load())
		}
	case <-ctx.Done():
		t.Fatal("MCP call did not stop")
	}
}

func TestServeRejectsRecursiveTaskServer(t *testing.T) {
	t.Setenv(nestingEnv, "1")
	err := Serve(context.Background(), agy.HeadlessConfig{})
	if err == nil || !strings.Contains(err.Error(), "recursive") {
		t.Fatalf("nested server was not rejected: %v", err)
	}
}
