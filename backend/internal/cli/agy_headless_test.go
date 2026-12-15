package cli

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aoagents/agent-orchestrator/backend/internal/adapters/agent/agy"
)

func TestAgyHeadlessCommandJSONRunMarker(t *testing.T) {
	var stdout, stderr bytes.Buffer
	failed := false
	execute := func(ctx context.Context, cfg agy.HeadlessConfig, start func(agy.HeadlessEvent) error) (agy.HeadlessResult, error) {
		if !cfg.UseCLIPermissions || !filepath.IsAbs(cfg.WorkspacePath) || cfg.Prompt != "a prompt" || cfg.Model != "sample-model" {
			t.Fatalf("unexpected headless options: %+v", cfg)
		}
		if err := start(agy.HeadlessEvent{Event: "started", Transport: agy.HeadlessTransport, RunID: "ao-run", ConversationID: "provider-conversation"}); err != nil {
			return agy.HeadlessResult{}, err
		}
		result := agy.HeadlessResult{
			Event: "result", Transport: agy.HeadlessTransport, RunID: "ao-run", ConversationID: "provider-conversation",
			Status: "SUCCESS", Response: "answer", Diagnostics: "warning on stderr",
		}
		if failed {
			result.Status = "ERROR"
			return result, errors.New("test provider failure")
		}
		return result, nil
	}
	for _, fail := range []bool{false, true} {
		failed = fail
		stdout.Reset()
		stderr.Reset()
		cmd := newAgyHeadlessCommand(execute)
		cmd.SilenceErrors, cmd.SilenceUsage = true, true
		cmd.SetOut(&stdout)
		cmd.SetErr(&stderr)
		cmd.SetArgs([]string{"--prompt", "a prompt", "--model", "sample-model", "--use-cli-permissions", "--json"})
		if err := cmd.Execute(); (err != nil) != fail {
			t.Fatalf("unexpected error: %v", err)
		}
		lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
		if len(lines) != 2 ||
			!strings.Contains(lines[0], `"event":"started","transport":"agy-print","runId":"ao-run"`) ||
			!strings.Contains(lines[1], `"event":"result","transport":"agy-print","runId":"ao-run"`) ||
			strings.Contains(stdout.String(), "warning") || !strings.Contains(stderr.String(), "warning") {
			t.Fatalf("unexpected stdout/stderr: %q %q", &stdout, &stderr)
		}
	}
}

func TestAgyHeadlessCommandRequiresCLIPolicy(t *testing.T) {
	cmd := newAgyHeadlessCommand(func(context.Context, agy.HeadlessConfig, func(agy.HeadlessEvent) error) (agy.HeadlessResult, error) {
		t.Fatal("ran without explicit CLI-policy opt-in")
		return agy.HeadlessResult{}, nil
	})
	cmd.SilenceErrors, cmd.SilenceUsage = true, true
	cmd.SetArgs([]string{"--prompt", "a prompt"})
	err := cmd.Execute()
	if err == nil || ExitCode(err) != 2 {
		t.Fatalf("expected usage error, got %v", err)
	}
}

func TestAgyHeadlessCommandIsRegistered(t *testing.T) {
	cmd, _, err := NewRootCommand(Deps{}).Find([]string{"agent", "agy-headless"})
	if err != nil || cmd.Name() != "agy-headless" {
		t.Fatalf("agy-headless not found: %v", err)
	}
}
