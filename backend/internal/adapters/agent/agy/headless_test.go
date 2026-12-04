package agy

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"reflect"
	"strings"
	"testing"
	"time"
)

const fixtureAgyID = "c3b66b04-872b-4fbe-a3a4-058a026ef20a"
const otherAgyID = "edb1c8c1-50ba-4f3f-87eb-412d0e9d47c3"

const initAgy = `{"event":"init","conversation_id":"` + fixtureAgyID + `","init":{"cwd":"/work","permission_mode":"request-review"}}` + "\n"
const successAgy = `{"event":"result","result":{"conversation_id":"` + fixtureAgyID + `","status":"SUCCESS","response":"answer"}}` + "\n"

func TestReadHeadlessStream(t *testing.T) {
	for _, test := range []struct {
		name, input, wantID, wantStatus string
		wantStart, wantError            bool
	}{
		{
			name: "official stream shape",
			input: initAgy + `{"event":"step_update","step_update":{"conversation_id":"` + fixtureAgyID +
				`","step_index":1,"state":"DONE","step_type":"agent_response","text_delta":"ignored until result"}}` + "\n" + successAgy,
			wantID: fixtureAgyID, wantStatus: "SUCCESS", wantStart: true,
		},
		{"unknown events cannot spoof AO marker", `{"event":"started","transport":"agy-print","runId":"injected"}` + "\n" + initAgy + successAgy, "", "SUCCESS", true, false},
		{"early failure without marker", `{"event":"result","result":{"conversation_id":"","status":"ERROR","error":"authentication required"}}`, "", "ERROR", false, false},
		{"malformed input", "not JSON", "", "ERROR", false, true},
		{"missing result", initAgy, "", "ERROR", true, true},
		{"success without init", successAgy, "", "ERROR", false, true},
		{"foreign resume", initAgy + successAgy, otherAgyID, "ERROR", false, true},
		{"foreign result", initAgy + strings.ReplaceAll(successAgy, fixtureAgyID, otherAgyID), "", "ERROR", true, true},
		{"duplicate init", initAgy + initAgy + successAgy, "", "ERROR", true, true},
		{"partial timeout is not successful", initAgy + strings.ReplaceAll(successAgy, `"response":"answer"`, `"response":"answer","finished_reason":"print_timeout"`), "", "INTERRUPTED", true, false},
		{"extra result", initAgy + successAgy + successAgy, "", "SUCCESS", true, true},
		{"invalid id", strings.ReplaceAll(initAgy, fixtureAgyID, "not-a-uuid") + successAgy, "", "ERROR", false, true},
		{"oversized line", strings.Repeat(" ", headlessLineLimit) + "\n" + initAgy + successAgy, "", "ERROR", false, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			var markers []HeadlessEvent
			result, err := readHeadlessStream(strings.NewReader(test.input), test.wantID, "", "ao-owned", func(e HeadlessEvent) error {
				markers = append(markers, e)
				return nil
			})
			if (err != nil) != test.wantError || result.Status != test.wantStatus {
				t.Fatalf("unexpected result: %+v, err %v", result, err)
			}
			if test.wantStart {
				want := HeadlessEvent{Event: "started", Transport: "agy-print", RunID: "ao-owned", ConversationID: fixtureAgyID}
				if len(markers) != 1 || markers[0] != want {
					t.Fatalf("got markers %+v, want %+v", markers, want)
				}
			} else if len(markers) != 0 || result.Transport != "" {
				t.Fatalf("false runtime attribution: %+v %+v", markers, result)
			}
			if !test.wantError && result.Status == "SUCCESS" && result.Response != "answer" {
				t.Fatalf("got response %q", result.Response)
			}
		})
	}
}

func TestHeadlessRunnerWithFakeCLI(t *testing.T) {
	fake, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	onStart := func(HeadlessEvent) error { return nil }
	for _, test := range []struct {
		name, status string
		err, marker  bool
	}{
		{"success", "SUCCESS", false, true},
		{"nonzero", "ERROR", true, true},
		{"timeout", "INTERRUPTED", true, true},
		{"malformed", "ERROR", true, false},
		{"model-mismatch", "ERROR", true, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			workspace := t.TempDir()
			calls := 0
			runner := headlessRunner{
				resolve: func(context.Context) (string, error) { return fake, nil },
				command: func(ctx context.Context, path string, args ...string) *exec.Cmd {
					calls++
					wantArgs := []string{"-p", "--literal\n100% & | \"quoted\"", "--output-format", "stream-json", "--disable-slash-commands", "--print-timeout", "2s", "--model", "some-model", "--effort", "high", "--conversation", fixtureAgyID}
					if path != fake || !reflect.DeepEqual(args, wantArgs) {
						t.Fatalf("unexpected command path/args: %q %q", path, args)
					}
					cmd := exec.CommandContext(ctx, path, "-test.run=^TestAgyPrintHelperProcess$")
					cmd.Env = append(os.Environ(), "AO_TEST_AGY_PRINT_HELPER="+test.name, "AO_TEST_AGY_PRINT_WORKSPACE="+workspace)
					return cmd
				},
			}
			cfg := HeadlessConfig{
				WorkspacePath: workspace, Prompt: "--literal\n100% & | \"quoted\"", Timeout: 2 * time.Second,
				Model: "some-model", Effort: "high", UseCLIPermissions: true, ConversationID: fixtureAgyID,
			}
			result, err := runner.run(context.Background(), cfg, onStart)
			if calls != 1 || (err != nil) != test.err || result.Status != test.status || (result.Transport == HeadlessTransport) != test.marker {
				t.Fatalf("command calls=%d, result=%+v, err=%v", calls, result, err)
			}
			if test.name == "model-mismatch" && !errors.Is(err, ErrHeadlessModelMismatch) {
				t.Fatalf("expected model mismatch, got %v", err)
			}
			if test.name == "success" && (result.Response != "answer" || result.Model != "some-model" ||
				!strings.Contains(result.Diagnostics, "tool denied; enable with a rule") ||
				strings.ContainsRune(result.Diagnostics, 0x1b)) {
				t.Fatalf("unexpected result or diagnostics: %+v", result)
			}
		})
	}
}

func TestHeadlessRequiresCLIPermissionOptIn(t *testing.T) {
	runner := headlessRunner{resolve: func(context.Context) (string, error) {
		t.Fatal("binary resolved without permission opt-in")
		return "", nil
	}}
	if _, err := runner.run(context.Background(), HeadlessConfig{WorkspacePath: t.TempDir(), Prompt: "test"}, nil); err == nil {
		t.Fatal("expected explicit policy error")
	}
}

func TestAgyPrintHelperProcess(t *testing.T) {
	mode := os.Getenv("AO_TEST_AGY_PRINT_HELPER")
	if mode == "" {
		return
	}
	here, hereErr := os.Stat(".")
	want, wantErr := os.Stat(os.Getenv("AO_TEST_AGY_PRINT_WORKSPACE"))
	if hereErr != nil || wantErr != nil || !os.SameFile(here, want) {
		os.Exit(9)
	}
	if _, err := os.Stdin.Read(make([]byte, 1)); err != io.EOF {
		os.Exit(8)
	}
	if mode == "malformed" {
		fmt.Fprintln(os.Stdout, "not NDJSON")
		os.Exit(3)
	}
	model := "some-model"
	if mode == "model-mismatch" {
		model = "other-model"
	}
	fmt.Fprint(os.Stdout, strings.Replace(initAgy, `"init":{`, `"init":{"model":"`+model+`",`, 1))
	if mode == "timeout" {
		time.Sleep(10 * time.Second)
		os.Exit(4)
	}
	fmt.Fprintln(os.Stderr, "\x1b[31mtool denied; enable with a rule\x1b[0m")
	fmt.Fprint(os.Stdout, successAgy)
	if mode == "nonzero" {
		os.Exit(3)
	}
	os.Exit(0)
}
