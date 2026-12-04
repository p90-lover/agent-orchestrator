//go:build !windows

package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestAgyHeadlessMCPStdio(t *testing.T) {
	ctx := t.Context()
	workspace := t.TempDir()
	binDir := t.TempDir()
	startedFile := filepath.Join(workspace, "started")
	const diagnostic = "fixture-cli-diagnostic"
	script := `#!/bin/sh
set -eu
test "$PWD" = "$AO_TEST_MCP_WORKSPACE"
test "$#" = 9
test "$1" = "-p"
test "$3" = "--output-format"
test "$4" = "stream-json"
test "$5" = "--disable-slash-commands"
test "$6" = "--print-timeout"
test "$7" = "10s"
test "$8" = "--model"
test "$9" = "test-model"
case "$2" in
  "match") init='"model":"test-model"' ;;
  "mismatch") init='"model":"different"' ;;
  "missing") init='' ;;
  "cancel") init='"model":"test-model"' ;;
  *) exit 9 ;;
esac
id="99785bda-13f8-4b54-92d6-8654cc79d84d"
printf '%s\n' 'fixture-cli-diagnostic' >&2
printf '%s\n' "{\"event\":\"init\",\"conversation_id\":\"$id\",\"init\":{$init}}"
if [ "$2" = "cancel" ]; then
  printf '%s' "$$" > "$AO_TEST_MCP_WORKSPACE/started"
  exec sleep 30
fi
printf '%s\n' "{\"event\":\"step_update\",\"step_update\":{\"text_delta\":\"not final\"}}"
printf '%s\n' "{\"event\":\"result\",\"result\":{\"conversation_id\":\"$id\",\"status\":\"SUCCESS\",\"response\":\"fixture final\"}}"
`
	if err := os.WriteFile(filepath.Join(binDir, "agy"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("AO_TEST_MCP_WORKSPACE", workspace)
	t.Setenv("AO_AGY_PRINT_MCP_ACTIVE", "")
	args := []string{"agent", "agy-headless-mcp", "--cwd", workspace, "--use-cli-permissions", "--timeout", "10s", "--model", "test-model"}
	binary := os.Getenv("AO_TEST_AGY_MCP_BINARY")
	if binary == "" {
		var err error
		binary, err = os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		args = append([]string{"-test.run=^TestAgyHeadlessMCPChild$", "--"}, args...)
	}
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Stderr = os.Stderr
	progress := make(chan *mcp.ProgressNotificationParams, 6)
	client := mcp.NewClient(&mcp.Implementation{Name: "fixture-host", Version: "1.0.0"}, &mcp.ClientOptions{
		ProgressNotificationHandler: func(_ context.Context, req *mcp.ProgressNotificationClientRequest) {
			progress <- req.Params
		},
	})
	session, err := client.Connect(ctx, &mcp.CommandTransport{Command: cmd, TerminateDuration: time.Second}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	tools, err := session.ListTools(ctx, nil)
	if err != nil || len(tools.Tools) != 1 || tools.Tools[0].Name != "run_agy_task" {
		t.Fatalf("unexpected tools: %+v, %v", tools, err)
	}
	call := func(ctx context.Context, prompt string) (*mcp.CallToolResult, error) {
		params := &mcp.CallToolParams{Name: "run_agy_task", Arguments: map[string]any{"prompt": prompt}}
		params.SetProgressToken("fixture-token-" + prompt)
		return session.CallTool(ctx, params)
	}
	waitForProgress := func(prompt string) {
		t.Helper()
		select {
		case p := <-progress:
			if p.ProgressToken != "fixture-token-"+prompt || p.Progress != 1 || p.Total != 0 || p.Message != "agy-print started" {
				t.Fatalf("invalid start badge: %+v", p)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("no verified start badge for %s", prompt)
		}
	}
	success, err := call(ctx, "match")
	if err != nil || success.IsError || len(success.Content) != 1 {
		t.Fatalf("unexpected success result: %+v, %v", success, err)
	}
	output, _ := success.StructuredContent.(map[string]any)
	content, ok := success.Content[0].(*mcp.TextContent)
	if !ok || content.Text != "fixture final" || output["model"] != "test-model" || output["status"] != "SUCCESS" || output["runId"] == "" {
		t.Fatalf("unverified model or unexpected answer: %+v", success)
	}
	waitForProgress("match")
	for _, prompt := range []string{"mismatch", "missing"} {
		failure, err := call(ctx, prompt)
		if err != nil || !failure.IsError || failure.StructuredContent != nil {
			t.Fatalf("unexpected mismatch result: %+v, %v", failure, err)
		}
		text, ok := failure.Content[0].(*mcp.TextContent)
		if !ok || !strings.Contains(text.Text, "pinned model") || strings.Contains(text.Text, diagnostic) {
			t.Fatalf("unexpected mismatch output: %+v", failure.Content)
		}
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := call(runCtx, "cancel")
		done <- err
	}()
	// No start progress should precede the verified launch. In particular,
	// mismatch and missing init models must never cause the running badge.
	waitForProgress("cancel")
	var pid int
	waitFor(t, func() bool {
		data, err := os.ReadFile(startedFile)
		if err != nil {
			return false
		}
		pid, err = strconv.Atoi(string(data))
		return err == nil && pid > 0
	})
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancel returned %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("canceled call did not return")
	}
	waitFor(t, func() bool { return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) })
}

func TestAgyHeadlessMCPUsesNativeHostPin(t *testing.T) {
	ctx := t.Context()
	workspace := t.TempDir()
	pinDir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	pinned := filepath.Join(pinDir, "antigravity")
	source := filepath.Join(pinDir, "fixture.go")
	const fixture = `package main
import ("fmt"; "os")
func main() {
	if len(os.Args) != 10 || os.Args[1] != "-p" || os.Args[2] != "go" || os.Args[8] != "--model" || os.Args[9] != "test-model" {
		os.Exit(17)
	}
	fmt.Println("{\"event\":\"init\",\"conversation_id\":\"99785bda-13f8-4b54-92d6-8654cc79d84d\",\"init\":{\"model\":\"test-model\"}}")
	fmt.Println("{\"event\":\"result\",\"result\":{\"conversation_id\":\"99785bda-13f8-4b54-92d6-8654cc79d84d\",\"status\":\"SUCCESS\",\"response\":\"pinned native CLI\"}}")
}
`
	if err := os.WriteFile(source, []byte(fixture), 0o600); err != nil {
		t.Fatal(err)
	}
	build := exec.CommandContext(ctx, filepath.Join(runtime.GOROOT(), "bin", "go"), "build", "-o", pinned, source)
	build.Env = append(os.Environ(), "GOWORK=off", "GOPROXY=off")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("compile native fixture: %v: %s", err, output)
	}

	// A PATH candidate is present and would leave a trail if discovered.
	binDir := t.TempDir()
	trail := filepath.Join(workspace, "fallback-ran")
	const fallback = "#!/bin/sh\nprintf 'fallback' > \"$AO_TEST_AGY_FALLBACK\"\nexit 19\n"
	if err := os.WriteFile(filepath.Join(binDir, "agy"), []byte(fallback), 0o700); err != nil {
		t.Fatal(err)
	}
	bindirReal, err := filepath.EvalSymlinks(binDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("AO_TEST_AGY_FALLBACK", trail)
	t.Setenv("AO_TEST_MCP_WORKSPACE", workspace)
	t.Setenv("AO_AGY_PRINT_MCP_ACTIVE", "")
	cmd := func(pin string) *exec.Cmd {
		args := []string{"agent", "agy-headless-mcp", "--cwd", workspace, "--use-cli-permissions", "--timeout", "10s",
			"--model", "test-model", "--agy-executable", pin}
		binary := os.Getenv("AO_TEST_AGY_MCP_BINARY")
		if binary == "" {
			binary, err = os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			args = append([]string{"-test.run=^TestAgyHeadlessMCPChild$", "--"}, args...)
		}
		return exec.CommandContext(ctx, binary, args...)
	}
	for _, pin := range []string{"", "agy", filepath.Join(pinDir, "missing", "antigravity"), filepath.Join(bindirReal, "agy")} {
		if output, err := cmd(pin).CombinedOutput(); err == nil || !strings.Contains(string(output), "--agy-executable:") {
			t.Fatalf("invalid pin %q should fail before the MCP handshake; got %v, %q", pin, err, output)
		}
	}

	client := mcp.NewClient(&mcp.Implementation{Name: "fixed-host", Version: "1.0.0"}, nil)
	session, err := client.Connect(ctx, &mcp.CommandTransport{Command: cmd(pinned), TerminateDuration: time.Second}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	call := func(arguments map[string]any) (*mcp.CallToolResult, error) {
		return session.CallTool(ctx, &mcp.CallToolParams{Name: "run_agy_task", Arguments: arguments})
	}
	result, err := call(map[string]any{"prompt": "go"})
	if err != nil || result.IsError || len(result.Content) != 1 || result.Content[0].(*mcp.TextContent).Text != "pinned native CLI" {
		t.Fatalf("did not run the pinned native fixture: %+v %v", result, err)
	}
	if rejected, err := call(map[string]any{"prompt": "go", "agy-executable": filepath.Join(bindirReal, "agy")}); err == nil && !rejected.IsError {
		t.Fatal("MCP request was allowed to include an executable override")
	}

	// Leave PATH available after startup, then invalidate the host pin.
	if err := os.Remove(pinned); err != nil {
		t.Fatal(err)
	}
	failure, err := call(map[string]any{"prompt": "go"})
	if err != nil || !failure.IsError || len(failure.Content) != 1 ||
		!strings.Contains(failure.Content[0].(*mcp.TextContent).Text, "pinned Antigravity CLI executable") {
		t.Fatalf("invalidated pin did not fail closed: %+v %v", failure, err)
	}
	if _, err := os.Stat(trail); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("PATH fallback ran or its trail could not be checked: %v", err)
	}
}

func waitFor(t *testing.T, f func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !f() {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for the fake CLI")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestAgyHeadlessMCPChild(t *testing.T) {
	if os.Getenv("AO_TEST_MCP_WORKSPACE") == "" {
		return
	}
	for i, arg := range os.Args {
		if arg == "--" {
			if err := executeWithDeps(DefaultDeps(), os.Args[i+1:]); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(ExitCode(err))
			}
			os.Exit(0)
		}
	}
	t.Fatal("helper arguments missing")
}
