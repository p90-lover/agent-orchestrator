package claudeacp

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"

	acpsdk "github.com/coder/acp-go-sdk"

	acpdriver "github.com/aoagents/agent-orchestrator/backend/internal/adapters/chatdriver/acp"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

func TestClaudeACPLaunchEnvAdvertisesProviderModels(t *testing.T) {
	t.Setenv("CLAUDE_MODEL_CONFIG", "")
	models := []ports.AgentModelInfo{
		{ID: "claude-opus-4-7"},
		{ID: "claude-sonnet-4-6"},
	}
	env := claudeACPLaunchEnv(map[string]string{"PROJECT_ENV": "kept"}, "/opt/claude", "", models)

	if env["CLAUDE_CODE_EXECUTABLE"] != "/opt/claude" || env["PROJECT_ENV"] != "kept" {
		t.Fatalf("launch env = %#v, want executable and project env preserved", env)
	}
	var config struct {
		AvailableModels []string `json:"availableModels"`
	}
	if err := json.Unmarshal([]byte(env["CLAUDE_MODEL_CONFIG"]), &config); err != nil {
		t.Fatalf("CLAUDE_MODEL_CONFIG = %q: %v", env["CLAUDE_MODEL_CONFIG"], err)
	}
	want := []string{"claude-opus-4-7", "claude-sonnet-4-6"}
	if !reflect.DeepEqual(config.AvailableModels, want) {
		t.Fatalf("availableModels = %v, want %v", config.AvailableModels, want)
	}
}

func TestClaudeACPLaunchEnvPreservesExplicitModelConfiguration(t *testing.T) {
	existing := `{"availableModels":["team-opus"],"modelOverrides":{"team-opus":"arn:team:opus"}}`
	env := claudeACPLaunchEnv(
		map[string]string{"CLAUDE_MODEL_CONFIG": existing},
		"/opt/claude",
		"",
		[]ports.AgentModelInfo{{ID: "claude-opus-4-7"}},
	)
	if env["CLAUDE_MODEL_CONFIG"] != existing {
		t.Fatalf("CLAUDE_MODEL_CONFIG = %q, want explicit user configuration preserved", env["CLAUDE_MODEL_CONFIG"])
	}
}

func TestClaudeACPLaunchEnvAddsModelsBesideExistingOverrides(t *testing.T) {
	t.Setenv("CLAUDE_MODEL_CONFIG", "")
	existing := `{"modelOverrides":{"claude-opus-4-7":"arn:team:opus"}}`
	env := claudeACPLaunchEnv(
		map[string]string{"CLAUDE_MODEL_CONFIG": existing},
		"/opt/claude",
		"",
		[]ports.AgentModelInfo{{ID: "claude-opus-4-7"}},
	)
	var config struct {
		AvailableModels []string          `json:"availableModels"`
		ModelOverrides  map[string]string `json:"modelOverrides"`
	}
	if err := json.Unmarshal([]byte(env["CLAUDE_MODEL_CONFIG"]), &config); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(config.AvailableModels, []string{"claude-opus-4-7"}) {
		t.Fatalf("availableModels = %v, want provider model", config.AvailableModels)
	}
	if config.ModelOverrides["claude-opus-4-7"] != "arn:team:opus" {
		t.Fatalf("modelOverrides = %v, want existing override preserved", config.ModelOverrides)
	}
}

func TestClaudeACPLaunchEnvPreservesInvalidModelConfiguration(t *testing.T) {
	for _, value := range []string{"null", "{"} {
		t.Run(value, func(t *testing.T) {
			env := claudeACPLaunchEnv(
				map[string]string{"CLAUDE_MODEL_CONFIG": value},
				"/opt/claude",
				"",
				[]ports.AgentModelInfo{{ID: "claude-opus-4-7"}},
			)
			if env["CLAUDE_MODEL_CONFIG"] != value {
				t.Fatalf("CLAUDE_MODEL_CONFIG = %q, want invalid user value %q preserved for ACP to report", env["CLAUDE_MODEL_CONFIG"], value)
			}
		})
	}
}

func TestClaudeACPLaunchEnvAdvertisesSelectedModelWithoutProviderCatalog(t *testing.T) {
	t.Setenv("CLAUDE_MODEL_CONFIG", "")
	env := claudeACPLaunchEnv(nil, "/opt/claude", "claude-opus-4-7", nil)
	var config struct {
		AvailableModels []string `json:"availableModels"`
	}
	if err := json.Unmarshal([]byte(env["CLAUDE_MODEL_CONFIG"]), &config); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(config.AvailableModels, []string{"claude-opus-4-7"}) {
		t.Fatalf("availableModels = %v, want the selected model even without provider discovery", config.AvailableModels)
	}
}

func TestClaudeACPLaunchEnvPreservesNativePickerWithoutProviderCatalog(t *testing.T) {
	t.Setenv("CLAUDE_MODEL_CONFIG", "")
	env := claudeACPLaunchEnv(nil, "/opt/claude", "sonnet", nil)
	if got := env["CLAUDE_MODEL_CONFIG"]; got != "" {
		t.Fatalf("CLAUDE_MODEL_CONFIG = %q, want native ACP picker preserved", got)
	}
}

func TestClaudeACPLaunchEnvAddsSelectedProviderModelAsCustomOption(t *testing.T) {
	t.Setenv("CLAUDE_MODEL_CONFIG", "")
	t.Setenv("ANTHROPIC_CUSTOM_MODEL_OPTION", "")
	env := claudeACPLaunchEnv(
		nil,
		"/opt/claude",
		"claude-fable-5",
		[]ports.AgentModelInfo{{ID: "claude-fable-5"}},
	)
	if got := env["ANTHROPIC_CUSTOM_MODEL_OPTION"]; got != "claude-fable-5" {
		t.Fatalf("ANTHROPIC_CUSTOM_MODEL_OPTION = %q, want selected provider model", got)
	}
}

func TestClaudeACPLaunchEnvDoesNotAddNativeAliasesAsCustomOptions(t *testing.T) {
	t.Setenv("CLAUDE_MODEL_CONFIG", "")
	t.Setenv("ANTHROPIC_CUSTOM_MODEL_OPTION", "")
	for _, alias := range []string{"default", "sonnet", "opus", "haiku", "fable", "opus[1m]"} {
		t.Run(alias, func(t *testing.T) {
			env := claudeACPLaunchEnv(nil, "/opt/claude", alias, []ports.AgentModelInfo{{ID: alias}})
			if got := env["ANTHROPIC_CUSTOM_MODEL_OPTION"]; got != "" {
				t.Fatalf("ANTHROPIC_CUSTOM_MODEL_OPTION = %q, want native alias omitted", got)
			}
		})
	}
}

func TestClaudeACPLaunchEnvPreservesExplicitCustomModelOption(t *testing.T) {
	t.Setenv("ANTHROPIC_CUSTOM_MODEL_OPTION", "")
	env := claudeACPLaunchEnv(
		map[string]string{"ANTHROPIC_CUSTOM_MODEL_OPTION": "team-model"},
		"/opt/claude",
		"claude-fable-5",
		[]ports.AgentModelInfo{{ID: "claude-fable-5"}},
	)
	if got := env["ANTHROPIC_CUSTOM_MODEL_OPTION"]; got != "team-model" {
		t.Fatalf("ANTHROPIC_CUSTOM_MODEL_OPTION = %q, want explicit user value preserved", got)
	}
}

func TestClaudeACPModelConfigSkipsDiscoveryWhenUserConfigurationMustBePreserved(t *testing.T) {
	t.Setenv("CLAUDE_MODEL_CONFIG", "")
	tests := []struct {
		name     string
		input    map[string]string
		preserve bool
	}{
		{name: "unset"},
		{name: "overrides can be merged", input: map[string]string{
			"CLAUDE_MODEL_CONFIG": `{"modelOverrides":{"team-opus":"arn:team:opus"}}`,
		}},
		{name: "explicit available models", input: map[string]string{
			"CLAUDE_MODEL_CONFIG": `{"availableModels":["team-opus"]}`,
		}, preserve: true},
		{name: "malformed", input: map[string]string{
			"CLAUDE_MODEL_CONFIG": `{`,
		}, preserve: true},
		{name: "null", input: map[string]string{
			"CLAUDE_MODEL_CONFIG": `null`,
		}, preserve: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, preserve := claudeACPModelConfig(tc.input)
			if preserve != tc.preserve {
				t.Fatalf("preserve = %v, want %v", preserve, tc.preserve)
			}
		})
	}
}

func claudeOptions(t *testing.T, meta map[string]any) map[string]any {
	t.Helper()
	claude, _ := meta["claudeCode"].(map[string]any)
	options, ok := claude["options"].(map[string]any)
	if !ok {
		t.Fatalf("claudeCode.options = %#v", meta)
	}
	return options
}

func TestClaudeSessionMetaAsksForThinkingSummariesOnlyWithoutAGateway(t *testing.T) {
	gateway := map[string]string{"ANTHROPIC_BASE_URL": "http://127.0.0.1:8317"}
	if _, ok := claudeOptions(t, claudeSessionMeta(acpdriver.LaunchConfig{Env: gateway}))["thinking"]; ok {
		t.Fatal("a gateway session must not set thinking")
	}
	thinking, _ := claudeOptions(t, claudeSessionMeta(acpdriver.LaunchConfig{}))["thinking"].(map[string]any)
	if thinking["type"] != "adaptive" || thinking["display"] != "summarized" {
		t.Fatalf("native session thinking = %#v", thinking)
	}
}

func TestClaudeSessionMetaStartsWithTheChosenEffort(t *testing.T) {
	// Seen live: a chat set to High on gemini-3.8-flash-high through CPA sent
	// output_config.effort "medium", because the ACP adapter offers no effort
	// option for a model Claude Code does not know.
	gateway := map[string]string{"ANTHROPIC_BASE_URL": "http://127.0.0.1:8317"}
	for _, effort := range []string{"low", "medium", "high", "xhigh", "max", " HIGH "} {
		got := claudeOptions(t, claudeSessionMeta(acpdriver.LaunchConfig{Env: gateway, Effort: effort}))["effort"]
		if got != strings.ToLower(strings.TrimSpace(effort)) {
			t.Fatalf("effort %q -> %#v", effort, got)
		}
	}
	for _, effort := range []string{"", "auto", "default"} {
		if got, ok := claudeOptions(t, claudeSessionMeta(acpdriver.LaunchConfig{Env: gateway, Effort: effort}))["effort"]; ok {
			t.Fatalf("effort %q must leave Claude Code's default, got %#v", effort, got)
		}
	}
	// CPA models' ladders run from none to ultra; those take the SDK's nearest level.
	for effort, want := range map[string]string{"none": "low", "minimal": "low", "ultra": "max"} {
		if got := claudeOptions(t, claudeSessionMeta(acpdriver.LaunchConfig{Env: gateway, Effort: effort}))["effort"]; got != want {
			t.Fatalf("effort %q -> %#v, want %q", effort, got, want)
		}
	}
}

func TestClaudeSessionMetaAsksForFastModeOnlyOnAnthropicsOwnAPI(t *testing.T) {
	t.Setenv(EnvRTKClaudeHook, "")
	t.Setenv(EnvRTKClaudePowerShellHook, "")
	gateway := map[string]string{"ANTHROPIC_BASE_URL": "http://127.0.0.1:8317"}
	// Not chosen: nothing in the flag settings, on either route.
	for _, env := range []map[string]string{nil, gateway} {
		if settings, ok := claudeOptions(t, claudeSessionMeta(acpdriver.LaunchConfig{Env: env}))["settings"]; ok {
			t.Fatalf("settings without fast mode or RTK = %#v", settings)
		}
	}
	// Chosen on the native API: fastMode goes into the session's flag settings.
	settings, _ := claudeOptions(t, claudeSessionMeta(acpdriver.LaunchConfig{FastMode: true}))["settings"].(map[string]any)
	if settings["fastMode"] != true {
		t.Fatalf("native fast mode settings = %#v", settings)
	}
	// Behind a gateway Claude Code refuses the setting (not_first_party), so it is never
	// sent there; the request body carries the choice instead (applyClaudeGatewayFastMode).
	if settings, ok := claudeOptions(t, claudeSessionMeta(acpdriver.LaunchConfig{Env: gateway, FastMode: true}))["settings"]; ok {
		t.Fatalf("gateway session sent fast mode settings %#v", settings)
	}
	// Fast mode joins RTK's hooks in the same settings rather than replacing them.
	hook := `"C:\Tools\rtk.exe" hook claude`
	env := map[string]string{EnvRTKClaudeHook: hook}
	settings, _ = claudeOptions(t, claudeSessionMeta(acpdriver.LaunchConfig{Env: env, FastMode: true}))["settings"].(map[string]any)
	if settings["fastMode"] != true {
		t.Fatalf("fast mode missing beside RTK hooks: %#v", settings)
	}
	pre, _ := settings["hooks"].(map[string]any)["PreToolUse"].([]any)
	if len(pre) != 1 || pre[0].(map[string]any)["matcher"] != "Bash" {
		t.Fatalf("RTK hooks lost beside fast mode: %#v", settings)
	}
	if _, ok := claudeOptions(t, claudeSessionMeta(acpdriver.LaunchConfig{Env: env}))["settings"].(map[string]any)["fastMode"]; ok {
		t.Fatal("RTK hooks alone turned fast mode on")
	}
}

// Behind a gateway Claude Code refuses its fastMode setting, so the choice goes
// into every request body through CLAUDE_CODE_EXTRA_BODY (CPA turns speed
// "fast" into Anthropic's fast-mode beta); a direct session uses the setting.
func TestClaudeGatewayFastModeAsksThroughTheRequestBody(t *testing.T) {
	t.Setenv(claudeCodeExtraBodyEnv, "")
	t.Setenv(EnvRTKClaudeHook, "")
	t.Setenv(EnvRTKClaudePowerShellHook, "")
	gatewayEnv := func(extra map[string]string) map[string]string {
		env := map[string]string{"ANTHROPIC_BASE_URL": ports.CPAGatewayBaseURL()}
		for key, value := range extra {
			env[key] = value
		}
		return env
	}
	body := func(t *testing.T, raw string) map[string]any {
		t.Helper()
		var decoded map[string]any
		if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
			t.Fatalf("%s = %q is not a JSON object: %v", claudeCodeExtraBodyEnv, raw, err)
		}
		return decoded
	}

	// Gateway + fast mode: speed "fast" in the extra body, never the refused setting.
	env := gatewayEnv(nil)
	applyClaudeGatewayFastMode(env, true, nil)
	if got := body(t, env[claudeCodeExtraBodyEnv]); len(got) != 1 || got["speed"] != "fast" {
		t.Fatalf("gateway extra body = %#v", got)
	}
	if settings, ok := claudeOptions(t, claudeSessionMeta(acpdriver.LaunchConfig{Env: gatewayEnv(nil), FastMode: true}))["settings"]; ok {
		t.Fatalf("gateway session also sent settings %#v", settings)
	}

	// An existing object keeps its fields.
	env = gatewayEnv(map[string]string{claudeCodeExtraBodyEnv: `{"metadata":{"user_id":"u-1"},"speed":"standard"}`})
	applyClaudeGatewayFastMode(env, true, nil)
	got := body(t, env[claudeCodeExtraBodyEnv])
	metadata, _ := got["metadata"].(map[string]any)
	if got["speed"] != "fast" || metadata["user_id"] != "u-1" || len(got) != 2 {
		t.Fatalf("merged extra body = %#v", got)
	}
	// The daemon's own value is merged the same way when the session has none.
	t.Setenv(claudeCodeExtraBodyEnv, `{"service_tier":"auto"}`)
	env = gatewayEnv(nil)
	applyClaudeGatewayFastMode(env, true, nil)
	if got := body(t, env[claudeCodeExtraBodyEnv]); got["speed"] != "fast" || got["service_tier"] != "auto" {
		t.Fatalf("extra body merged over the daemon's = %#v", got)
	}
	t.Setenv(claudeCodeExtraBodyEnv, "")

	// A value that is not a JSON object is left as it is.
	for _, existing := range []string{`["speed"]`, `not json`, `null`, `"fast"`} {
		env = gatewayEnv(map[string]string{claudeCodeExtraBodyEnv: existing})
		applyClaudeGatewayFastMode(env, true, nil)
		if env[claudeCodeExtraBodyEnv] != existing {
			t.Fatalf("non-object %q was rewritten to %q", existing, env[claudeCodeExtraBodyEnv])
		}
	}

	// A direct session takes the setting and no extra body.
	env = map[string]string{}
	applyClaudeGatewayFastMode(env, true, nil)
	if value, ok := env[claudeCodeExtraBodyEnv]; ok {
		t.Fatalf("direct session got an extra body %q", value)
	}
	settings, _ := claudeOptions(t, claudeSessionMeta(acpdriver.LaunchConfig{FastMode: true}))["settings"].(map[string]any)
	if settings["fastMode"] != true {
		t.Fatalf("direct fast mode settings = %#v", settings)
	}

	// Fast mode off: neither, on either route.
	for _, env := range []map[string]string{{}, gatewayEnv(nil)} {
		applyClaudeGatewayFastMode(env, false, nil)
		if value, ok := env[claudeCodeExtraBodyEnv]; ok {
			t.Fatalf("extra body %q without fast mode", value)
		}
		if settings, ok := claudeOptions(t, claudeSessionMeta(acpdriver.LaunchConfig{Env: env}))["settings"]; ok {
			t.Fatalf("settings %#v without fast mode", settings)
		}
	}
}

func TestClaudeSessionOptionsSetEffortOnlyWhereOffered(t *testing.T) {
	options := claudeSessionOptions(ports.ChatTurnSettings{Model: "m", Effort: "minimal"})
	if len(options) != 2 || options[0].IfOffered || options[1] != (acpdriver.SessionOption{ID: "effort", Value: "low", IfOffered: true}) {
		t.Fatalf("options = %#v", options)
	}
	if options := claudeSessionOptions(ports.ChatTurnSettings{Effort: "auto"}); len(options) != 0 {
		t.Fatalf("auto sent %#v", options)
	}
}

func TestClaudeSessionMetaRegistersRTKOnlyWhenCodingToolsPassesIt(t *testing.T) {
	t.Setenv(EnvRTKClaudeHook, "")
	t.Setenv(EnvRTKClaudePowerShellHook, "")
	if _, ok := claudeOptions(t, claudeSessionMeta(acpdriver.LaunchConfig{}))["settings"]; ok {
		t.Fatal("no RTK hook without Coding Tools asking for one")
	}
	hook := `"C:\Users\me\AppData\Local\Microsoft\WinGet\Links\rtk.exe" hook claude`
	settings, _ := claudeOptions(t, claudeSessionMeta(acpdriver.LaunchConfig{Env: map[string]string{EnvRTKClaudeHook: hook}}))["settings"].(map[string]any)
	pre, _ := settings["hooks"].(map[string]any)["PreToolUse"].([]any)
	if len(pre) != 1 {
		t.Fatalf("PreToolUse = %#v", settings)
	}
	entry := pre[0].(map[string]any)
	command := entry["hooks"].([]any)[0].(map[string]any)
	if entry["matcher"] != "Bash" || command["type"] != "command" || command["command"] != hook {
		t.Fatalf("RTK entry = %#v", entry)
	}
	// The daemon's environment works too (AO passes it on to every agent), and a session's own
	// empty value turns it off.
	t.Setenv(EnvRTKClaudeHook, hook)
	if _, ok := claudeOptions(t, claudeSessionMeta(acpdriver.LaunchConfig{}))["settings"]; !ok {
		t.Fatal("the daemon's RTK hook was not used")
	}
	if _, ok := claudeOptions(t, claudeSessionMeta(acpdriver.LaunchConfig{Env: map[string]string{EnvRTKClaudeHook: ""}}))["settings"]; ok {
		t.Fatal("a session's empty RTK hook must turn it off")
	}
	for _, bad := range []string{"rtk hook claude\nrm -rf /", "\x00"} {
		if _, ok := claudeOptions(t, claudeSessionMeta(acpdriver.LaunchConfig{Env: map[string]string{EnvRTKClaudeHook: bad}}))["settings"]; ok {
			t.Fatalf("a malformed hook %q was registered", bad)
		}
	}
}

func TestClaudeSessionMetaRegistersRTKForThePowerShellToolWhenCodingToolsPassesIt(t *testing.T) {
	// Seen 2026-11-12: Claude Code's agents on Windows ran 6,283 of 13,087 commands in three
	// days through its PowerShell tool, and a hook that matched Bash only rewrote none of them.
	t.Setenv(EnvRTKClaudeHook, "")
	t.Setenv(EnvRTKClaudePowerShellHook, "")
	bash := `"C:\Users\me\rtk.exe" hook claude`
	powershell := `o=$("C:\Users\me\rtk.exe" hook claude); s=$?; printf '%s' "$o"; exit $s`
	hooks := func(env map[string]string) map[string]string {
		settings, _ := claudeOptions(t, claudeSessionMeta(acpdriver.LaunchConfig{Env: env}))["settings"].(map[string]any)
		if settings == nil {
			return nil
		}
		byMatcher := map[string]string{}
		for _, item := range settings["hooks"].(map[string]any)["PreToolUse"].([]any) {
			entry := item.(map[string]any)
			command := entry["hooks"].([]any)[0].(map[string]any)
			if command["type"] != "command" {
				t.Fatalf("RTK entry = %#v", entry)
			}
			byMatcher[entry["matcher"].(string)] = command["command"].(string)
		}
		return byMatcher
	}
	got := hooks(map[string]string{EnvRTKClaudeHook: bash, EnvRTKClaudePowerShellHook: powershell})
	if len(got) != 2 || got["Bash"] != bash || got["PowerShell"] != powershell {
		t.Fatalf("RTK hooks = %#v", got)
	}
	// Each tool's hook stands alone: either one may be off.
	if got := hooks(map[string]string{EnvRTKClaudePowerShellHook: powershell}); len(got) != 1 || got["PowerShell"] != powershell {
		t.Fatalf("PowerShell only = %#v", got)
	}
	if got := hooks(map[string]string{EnvRTKClaudeHook: bash}); len(got) != 1 || got["Bash"] != bash {
		t.Fatalf("Bash only = %#v", got)
	}
	// The daemon's environment works too, and a session's own empty value turns it off.
	t.Setenv(EnvRTKClaudePowerShellHook, powershell)
	if got := hooks(nil); got["PowerShell"] != powershell {
		t.Fatalf("the daemon's PowerShell hook was not used: %#v", got)
	}
	if got := hooks(map[string]string{EnvRTKClaudePowerShellHook: ""}); got != nil {
		t.Fatalf("a session's empty PowerShell hook must turn it off: %#v", got)
	}
	if got := hooks(map[string]string{EnvRTKClaudePowerShellHook: "rtk hook claude\nrm -rf /"}); got != nil {
		t.Fatalf("a malformed PowerShell hook was registered: %#v", got)
	}
}

func TestClaudeSessionMetaNeverLoadsThePersonsOwnSettings(t *testing.T) {
	// Seen live: the person's ~/.claude outputStyle "Learning" reached an AO reviewer, which
	// then asked what to do instead of reviewing. Every session, gateway or native, reads
	// only the project's and the worktree's settings.
	gateway := map[string]string{"ANTHROPIC_BASE_URL": "http://127.0.0.1:8317"}
	for _, cfg := range []acpdriver.LaunchConfig{{}, {Env: gateway}, {Env: gateway, SystemPrompt: "AO standing instructions"}} {
		sources, _ := claudeOptions(t, claudeSessionMeta(cfg))["settingSources"].([]string)
		if strings.Join(sources, ",") != "project,local" {
			t.Fatalf("settingSources = %#v for %#v", sources, cfg.Env)
		}
	}
}

func TestClaudeSessionMetaKeepsClaudeCodeFromWakingItselfOutsideATurn(t *testing.T) {
	// Seen live: a chat ended its turn with a Monitor armed; the cycle the Monitor
	// woke ran outside every AO turn and its permission request waited for hours
	// with nothing showing it. No session, gateway or native, gets a way to wake
	// itself that AO cannot see.
	gateway := map[string]string{"ANTHROPIC_BASE_URL": "http://127.0.0.1:8317"}
	for _, cfg := range []acpdriver.LaunchConfig{{}, {Env: gateway}, {Env: gateway, SystemPrompt: "AO standing instructions"}} {
		options := claudeOptions(t, claudeSessionMeta(cfg))
		disallowed, _ := options["disallowedTools"].([]string)
		if strings.Join(disallowed, ",") != "Monitor,ScheduleWakeup" {
			t.Fatalf("disallowedTools = %#v for %#v", options["disallowedTools"], cfg.Env)
		}
		env, _ := options["env"].(map[string]string)
		if env["CLAUDE_CODE_DISABLE_BACKGROUND_TASKS"] != "1" || env["CLAUDE_CODE_DISABLE_CRON"] != "1" || len(env) != 2 {
			t.Fatalf("env = %#v for %#v", options["env"], cfg.Env)
		}
	}
	// Each session's list is its own: changing one never changes the next session's.
	first := claudeOptions(t, claudeSessionMeta(acpdriver.LaunchConfig{}))["disallowedTools"].([]string)
	first[0] = "Read"
	if again := claudeOptions(t, claudeSessionMeta(acpdriver.LaunchConfig{}))["disallowedTools"].([]string); again[0] != "Monitor" {
		t.Fatalf("a session's change leaked into the next: %#v", again)
	}
}

func TestClaudeSessionMetaAppendsWithoutReplacingPreset(t *testing.T) {
	meta := claudeSessionMeta(acpdriver.LaunchConfig{SystemPrompt: "AO standing instructions"})
	prompt, ok := meta["systemPrompt"].(map[string]any)
	if !ok {
		t.Fatalf("systemPrompt = %#v", meta["systemPrompt"])
	}
	if prompt["type"] != "preset" || prompt["preset"] != "claude_code" || prompt["append"] != "AO standing instructions" {
		t.Fatalf("systemPrompt = %#v", prompt)
	}
}

// A session with no standing instructions (a plain chat, a subagent) still appends
// to the preset: with nothing appended Claude Code opens with the Agent SDK
// sentence that Antigravity refuses with a fake 429.
func TestClaudeSessionMetaAlwaysAppendsSoTheSessionKeepsThePresetIdentity(t *testing.T) {
	for _, cfg := range []acpdriver.LaunchConfig{{}, {SystemPrompt: "   "}} {
		prompt, ok := claudeSessionMeta(cfg)["systemPrompt"].(map[string]any)
		if !ok {
			t.Fatalf("systemPrompt missing for %#v", cfg)
		}
		appended, _ := prompt["append"].(string)
		if prompt["type"] != "preset" || prompt["preset"] != "claude_code" || strings.TrimSpace(appended) == "" {
			t.Fatalf("systemPrompt = %#v for %#v", prompt, cfg)
		}
		if strings.Contains(appended, "Claude Agent SDK") {
			t.Fatalf("the appended context must not restate the SDK identity: %q", appended)
		}
	}
}

func TestClaudeSessionMetaNeverIncludesReplayContext(t *testing.T) {
	meta := claudeSessionMeta(acpdriver.LaunchConfig{SystemPrompt: "AO standing instructions"})
	prompt := meta["systemPrompt"].(map[string]any)
	if strings.Contains(prompt["append"].(string), "replayed-conversation") {
		t.Fatal("replay context entered the system prompt")
	}
}

func TestClaudeSessionModeUsesAdapterModeIDs(t *testing.T) {
	tests := map[ports.PermissionMode]string{
		ports.PermissionModeDefault:           "",
		ports.PermissionModeAcceptEdits:       "acceptEdits",
		ports.PermissionModeAuto:              "auto",
		ports.PermissionModeBypassPermissions: "bypassPermissions",
	}
	for permission, want := range tests {
		if got := claudeSessionMode(permission); got != want {
			t.Errorf("mode(%q) = %q, want %q", permission, got, want)
		}
	}
}

func TestClaudeSessionOptionsUseACPConfigIDs(t *testing.T) {
	got := claudeSessionOptions(ports.ChatTurnSettings{Model: "sonnet", Effort: "high"})
	want := []acpdriver.SessionOption{{ID: "model", Value: "sonnet"}, {ID: "effort", Value: "high", IfOffered: true}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("options = %#v, want %#v", got, want)
	}
}

func TestValidateClaudeACPExecutableRejectsWindowsCommandShims(t *testing.T) {
	tests := []struct {
		name    string
		binary  string
		goos    string
		wantErr bool
	}{
		{name: "native executable", binary: `C:\\npm\\claude.exe`, goos: "windows"},
		{name: "cmd shim", binary: `C:\\npm\\claude.cmd`, goos: "windows", wantErr: true},
		{name: "bat shim", binary: `C:\\npm\\claude.BAT`, goos: "windows", wantErr: true},
		{name: "non-Windows shim", binary: "/tmp/claude.cmd", goos: "linux"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := validateClaudeACPExecutable(tc.binary, tc.goos)
			if (err != nil) != tc.wantErr {
				t.Fatalf("validateClaudeACPExecutable(%q, %q) error = %v, wantErr %v", tc.binary, tc.goos, err, tc.wantErr)
			}
			if tc.wantErr && !strings.Contains(err.Error(), "native claude.exe") {
				t.Fatalf("error = %q, want actionable native executable guidance", err)
			}
		})
	}
}

func TestRuntimeCommandOverride(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("AO_CLAUDE_ACP_COMMAND", executable)
	launch, err := resolveRuntime(context.Background())
	if err != nil {
		t.Fatalf("resolveRuntime: %v", err)
	}
	if launch.command != executable || len(launch.args) != 0 {
		t.Fatalf("runtime = %#v", launch)
	}
}

type rejectedClaudePlugin struct {
	binary     string
	workingDir string
	env        map[string]string
}

func (p rejectedClaudePlugin) ResolveBinary(context.Context) (string, error) { return p.binary, nil }
func (p *rejectedClaudePlugin) ValidateLaunchAuth(_ context.Context, workingDir string, env map[string]string) (ports.AgentAuthStatus, error) {
	p.workingDir = workingDir
	p.env = env
	return ports.AgentAuthStatusUnauthorized, nil
}

func TestCapabilityProbeDoesNotUseDaemonGlobalClaudeAuth(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("AO_CLAUDE_ACP_COMMAND", executable)
	_, err = New(&rejectedClaudePlugin{binary: executable}, nil, nil).Probe(context.Background())
	if err != nil {
		t.Fatalf("Probe error = %v, want capability probe independent of global auth", err)
	}
}

func TestLaunchAuthBlocksAConfirmedProjectCredentialRejection(t *testing.T) {
	plugin := &rejectedClaudePlugin{binary: "/tmp/claude"}
	env := map[string]string{"CLAUDE_CODE_USE_BEDROCK": "1", "AWS_PROFILE": "project-profile"}
	err := validateClaudeLaunchAuth(
		context.Background(), plugin, "/work/project", env, nil,
	)
	if !errors.Is(err, ports.ErrAgentAuthRequired) {
		t.Fatalf("launch auth error = %v, want ErrAgentAuthRequired", err)
	}
	if plugin.workingDir != "/work/project" || !reflect.DeepEqual(plugin.env, env) {
		t.Fatalf("launch auth context = dir %q env %#v, want project cwd and merged launch env", plugin.workingDir, plugin.env)
	}
}

func TestClaudePromptResponseFailureRequiresStructuredLoginAction(t *testing.T) {
	response := acpsdk.PromptResponse{
		StopReason: acpsdk.StopReasonEndTurn,
		Meta: map[string]any{"jetbrains": map[string]any{"air": map[string]any{
			"version": float64(1),
			"sessionFailure": map[string]any{
				"id": "auth-expired", "severity": "error",
				"title":   "Your login has expired.",
				"details": "Run /login to sign in again.",
				"actions": []any{"login"},
			},
		}}},
	}

	err := claudePromptResponseFailure(response)
	if !errors.Is(err, ports.ErrChatAuthRequired) {
		t.Fatalf("error = %v, want ErrChatAuthRequired", err)
	}
}

func TestClaudePromptResponseFailureIgnoresAssistantAuthProse(t *testing.T) {
	response := acpsdk.PromptResponse{
		StopReason: acpsdk.StopReasonEndTurn,
		Meta:       map[string]any{"assistantMessage": "Your OAuth token has expired; please run /login."},
	}
	if err := claudePromptResponseFailure(response); err != nil {
		t.Fatalf("assistant prose classified as terminal auth failure: %v", err)
	}
}

func TestClaudeAuthRejectionNotifiesDaemon(t *testing.T) {
	called := 0
	callback := claudeAuthRejected(func() { called++ })
	callback()
	if called != 1 {
		t.Fatalf("daemon callback calls = %d, want 1", called)
	}
}
