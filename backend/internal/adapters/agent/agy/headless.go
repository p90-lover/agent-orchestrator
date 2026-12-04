package agy

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/aoagents/agent-orchestrator/backend/internal/adapters/agent/binaryutil"
	aoprocess "github.com/aoagents/agent-orchestrator/backend/internal/process"
)

// HeadlessTransport identifies an Orchestrator-launched agy print process.
// Keep it distinct from Antigravity ACP and from a proposed model selection.
const HeadlessTransport = "agy-print"

// ErrHeadlessModelMismatch means the local CLI could not attest the explicitly pinned model.
var ErrHeadlessModelMismatch = errors.New("Antigravity CLI did not report the pinned model in its initialization")

const (
	DefaultHeadlessTimeout  = 10 * time.Minute
	MaxHeadlessTimeout      = 2 * time.Hour
	headlessLineLimit       = 4 << 20
	headlessStreamLimit     = 32 << 20
	headlessDiagnosticLimit = 16 << 10
)

type HeadlessConfig struct {
	WorkspacePath  string
	Prompt         string
	Model          string
	Effort         string
	ConversationID string
	Timeout        time.Duration
	// UseCLIPermissions knowingly delegates tool policy to the installed CLI.
	// There is no AO approval callback in print mode.
	UseCLIPermissions bool
	// PinnedExecutable is set only by a trusted local host. No discovery or
	// fallback is attempted when it is present.
	PinnedExecutable *HeadlessExecutable
}

// HeadlessEvent is AO-originated metadata, emitted only after our launched
// process produces the documented init event for the intended conversation.
type HeadlessEvent struct {
	Event          string `json:"event"`
	Transport      string `json:"transport"`
	RunID          string `json:"runId"`
	ConversationID string `json:"conversationId"`
	Model          string `json:"model,omitempty"`
}

type HeadlessResult struct {
	Event          string `json:"event"`
	Transport      string `json:"transport,omitempty"`
	RunID          string `json:"runId,omitempty"`
	ConversationID string `json:"conversationId,omitempty"`
	Model          string `json:"model,omitempty"`
	// Status is the outcome of the provider turn and process. SUCCESS does not
	// prove that tools ran; the CLI can soft-deny a tool and still return success.
	Status      string `json:"status"`
	Response    string `json:"response,omitempty"`
	Diagnostics string `json:"-"`
}

type headlessRunner struct {
	resolve func(context.Context) (string, error)
	command func(context.Context, string, ...string) *exec.Cmd
}

// RunHeadless invokes one prompt using the installed stock agy executable.
// It never falls back to ACP, starts an AO session, or attempts interactive login.
// onStart should return promptly, and can abort execution by returning an error.
func RunHeadless(ctx context.Context, cfg HeadlessConfig, onStart func(HeadlessEvent) error) (HeadlessResult, error) {
	return (headlessRunner{resolve: resolveHeadlessBinary, command: aoprocess.CommandContext}).run(ctx, cfg, onStart)
}

func resolveHeadlessBinary(ctx context.Context) (string, error) {
	if runtime.GOOS != "windows" {
		return ResolveAgyBinary(ctx)
	}
	// Passing arbitrary prompt text to a .cmd/.bat launcher would involve
	// cmd.exe parsing and truncate multiline text. Ask for a native install.
	spec := agyBinarySpec
	spec.WinNames = []string{"agy.exe"}
	spec.WinPaths = []binaryutil.WinPath{
		{Base: binaryutil.WinAppData, Parts: []string{"npm", "agy.exe"}},
		{Base: binaryutil.WinHome, Parts: []string{".cargo", "bin", "agy.exe"}},
	}
	path, err := binaryutil.ResolveBinary(ctx, spec)
	if err != nil {
		return "", fmt.Errorf("install the native Antigravity CLI (agy.exe) and put it on PATH: %w", err)
	}
	return path, nil
}

// ValidHeadlessModelSlug rejects whitespace, option-looking tokens and non-slug characters.
func ValidHeadlessModelSlug(model string) bool {
	if len(model) < 1 || len(model) > 128 {
		return false
	}
	for i, r := range model {
		if r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			continue
		}
		if i == 0 || (r != '-' && r != '_' && r != '.') {
			return false
		}
	}
	return true
}

func headlessArgs(cfg HeadlessConfig) ([]string, time.Duration, error) {
	if !cfg.UseCLIPermissions {
		return nil, 0, errors.New("agy print mode requires explicit use of Antigravity CLI permissions")
	}
	if strings.TrimSpace(cfg.Prompt) == "" || strings.ContainsRune(cfg.Prompt, 0) {
		return nil, 0, errors.New("agy print mode requires a nonempty prompt without NUL bytes")
	}
	if !filepath.IsAbs(cfg.WorkspacePath) {
		return nil, 0, errors.New("agy print mode requires an absolute workspace directory")
	}
	timeout := cfg.Timeout
	if timeout == 0 {
		timeout = DefaultHeadlessTimeout
	}
	if timeout < time.Second || timeout > MaxHeadlessTimeout {
		return nil, 0, fmt.Errorf("agy print timeout must be between one second and %s", MaxHeadlessTimeout)
	}
	args := []string{"-p", cfg.Prompt, "--output-format", "stream-json", "--disable-slash-commands", "--print-timeout", timeout.String()}
	if model := strings.TrimSpace(cfg.Model); model != "" {
		if !ValidHeadlessModelSlug(model) {
			return nil, 0, errors.New("invalid Antigravity model slug")
		}
		args = append(args, "--model", model)
	}
	if effort := strings.TrimSpace(cfg.Effort); effort != "" {
		args = append(args, "--effort", effort)
	}
	if cfg.ConversationID != "" {
		if !validHeadlessConversationID(cfg.ConversationID) {
			return nil, 0, errors.New("invalid Antigravity conversation ID")
		}
		args = append(args, "--conversation", cfg.ConversationID)
	}
	return args, timeout, nil
}

func (r headlessRunner) run(ctx context.Context, cfg HeadlessConfig, onStart func(HeadlessEvent) error) (HeadlessResult, error) {
	result := HeadlessResult{Event: "result", Status: "ERROR"}
	args, timeout, err := headlessArgs(cfg)
	if err != nil {
		return result, err
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var path string
	if cfg.PinnedExecutable == nil {
		path, err = r.resolve(runCtx)
	} else {
		path, err = cfg.PinnedExecutable.verifiedPath()
	}
	if err != nil {
		return result, err
	}
	if !filepath.IsAbs(path) || (runtime.GOOS == "windows" && !strings.EqualFold(filepath.Ext(path), ".exe")) {
		return result, errors.New("agy print mode requires an absolute native executable path")
	}
	cmd := r.command(runCtx, path, args...)
	cmd.Dir = cfg.WorkspacePath
	cmd.WaitDelay = 2 * time.Second
	// A nil Stdin connects the process to the null device. Never allocate a TTY.
	diagnostics := headlessDiagnostics{}
	cmd.Stderr = &diagnostics
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return result, fmt.Errorf("open agy print output: %w", err)
	}
	defer stdout.Close()
	if err := cmd.Start(); err != nil {
		// exec errors may contain the command arguments. Do not expose prompts.
		return result, errors.New("could not start the installed Antigravity CLI")
	}
	// Cancel closes our reader even if a descendant inherited agy's pipe.
	stopClose := context.AfterFunc(runCtx, func() { _ = stdout.Close() })
	defer stopClose()
	result, parseErr := readHeadlessStream(stdout, cfg.ConversationID, strings.TrimSpace(cfg.Model), uuid.NewString(), onStart)
	if parseErr != nil {
		cancel()
	}
	waitErr := cmd.Wait()
	result.Diagnostics = diagnostics.String()
	if errors.Is(runCtx.Err(), context.DeadlineExceeded) || ctx.Err() != nil {
		result.Status = "INTERRUPTED"
		if ctx.Err() != nil {
			return result, ctx.Err()
		}
		return result, context.DeadlineExceeded
	}
	if parseErr != nil {
		result.Status = "ERROR"
		return result, parseErr
	}
	if result.Status != "SUCCESS" {
		return result, fmt.Errorf("Antigravity CLI ended with status %s", result.Status)
	}
	if waitErr != nil {
		result.Status = "ERROR"
		return result, errors.New("Antigravity CLI did not exit successfully")
	}
	return result, nil
}

type headlessDiagnostics struct {
	data []byte
}

func (d *headlessDiagnostics) Write(p []byte) (int, error) {
	n := min(len(p), headlessDiagnosticLimit-len(d.data))
	d.data = append(d.data, p[:n]...)
	return len(p), nil
}

func (d *headlessDiagnostics) String() string {
	// These diagnostics are for the local console only. Avoid terminal escapes
	// and never copy them into the machine-readable run marker.
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' || (r >= ' ' && r != '\x7f' && (r < '\u0080' || r > '\u009f')) {
			return r
		}
		return -1
	}, strings.TrimSpace(string(d.data)))
}

type headlessWireEvent struct {
	Event          string `json:"event"`
	ConversationID string `json:"conversation_id"`
	Init           *struct {
		Model string `json:"model"`
	} `json:"init"`
	Result *struct {
		ConversationID string `json:"conversation_id"`
		Status         string `json:"status"`
		Response       string `json:"response"`
		FinishedReason string `json:"finished_reason"`
	} `json:"result"`
}

// readHeadlessStream trusts only the transport envelopes from the child we
// spawned. Agent text and tool events cannot update AO permissions or run IDs.
func readHeadlessStream(r io.Reader, wantID, wantModel, runID string, onStart func(HeadlessEvent) error) (HeadlessResult, error) {
	out := HeadlessResult{Event: "result", Status: "ERROR"}
	limited := &io.LimitedReader{R: r, N: headlessStreamLimit + 1}
	scan := bufio.NewScanner(limited)
	scan.Buffer(make([]byte, 16<<10), headlessLineLimit)
	finished := false
	for scan.Scan() {
		if len(bytes.TrimSpace(scan.Bytes())) == 0 {
			continue
		}
		if finished {
			return out, errors.New("unexpected agy print event after final result")
		}
		var wire headlessWireEvent
		if json.Unmarshal(scan.Bytes(), &wire) != nil || wire.Event == "" {
			return out, errors.New("malformed agy print output; wire format requires stream-json")
		}
		switch wire.Event {
		case "init":
			if out.RunID != "" || wire.Init == nil ||
				!validHeadlessConversationID(wire.ConversationID) || (wantID != "" && wantID != wire.ConversationID) {
				return out, errors.New("invalid agy print conversation initialization")
			}
			if wantModel != "" && wire.Init.Model != wantModel {
				return out, ErrHeadlessModelMismatch
			}
			out.Transport, out.RunID, out.ConversationID = HeadlessTransport, runID, wire.ConversationID
			// Without an explicit pin, do not claim which model the provider used.
			out.Model = wantModel
			if onStart != nil {
				if err := onStart(HeadlessEvent{Event: "started", Transport: out.Transport, RunID: out.RunID, ConversationID: out.ConversationID, Model: out.Model}); err != nil {
					return out, err
				}
			}
		case "result":
			if wire.Result == nil || !validHeadlessStatus(wire.Result.Status) ||
				(out.RunID == "" && (wire.Result.Status == "SUCCESS" || wire.Result.ConversationID != "")) ||
				(out.RunID != "" && wire.Result.ConversationID != out.ConversationID) {
				return out, errors.New("invalid agy print result")
			}
			out.Status, out.Response = wire.Result.Status, wire.Result.Response
			// Some CLI versions return a partial response when a print timeout
			// expires. Never report it as a finished successful run.
			if out.Status == "SUCCESS" {
				switch wire.Result.FinishedReason {
				case "":
				case "print_timeout", "interrupted":
					out.Status = "INTERRUPTED"
				default:
					out.Status = "ERROR"
				}
			}
			finished = true
		}
	}
	if scan.Err() != nil || limited.N == 0 {
		return out, errors.New("could not read agy print output within stream limits")
	}
	if !finished {
		return out, errors.New("Antigravity CLI exited without a print result")
	}
	return out, nil
}

func validHeadlessStatus(s string) bool {
	switch s {
	case "SUCCESS", "ERROR", "CANCELED", "INTERRUPTED", "INVALID", "WAITING", "RUNNING":
		return true
	default:
		return false
	}
}

func validHeadlessConversationID(value string) bool {
	id, err := uuid.Parse(value)
	return err == nil && value == id.String()
}
