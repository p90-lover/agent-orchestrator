package sessionmanager

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

func TestSessionContextWindowSurvivesRestartWithoutGateway(t *testing.T) {
	dataDir := t.TempDir()
	var options ports.SessionGateway
	if err := json.Unmarshal([]byte(`{"provider":"","model":"openai/gpt-5.5","contextWindow":32768}`), &options); err != nil {
		t.Fatal(err)
	}
	first := &Manager{dataDir: dataDir, logger: slog.Default()}
	if err := first.gateways.set(dataDir, "native-context", options); err != nil {
		t.Fatal(err)
	}
	restarted := &Manager{dataDir: dataDir, logger: slog.Default()}
	got, ok := restarted.gateways.get(dataDir, "native-context")
	if !ok || got.Enabled() {
		t.Fatalf("native context options=%+v present=%v; must survive without enabling CPA", got, ok)
	}
	raw, err := json.Marshal(got)
	if err != nil || !strings.Contains(string(raw), `"contextWindow":32768`) {
		t.Fatalf("context window lost on restart: %s, %v", raw, err)
	}
	env := map[string]string{"OPENAI_BASE_URL": "https://own-provider.example/v1"}
	restarted.applySessionGateway(env, "native-context", false)
	if env["OPENAI_BASE_URL"] != "https://own-provider.example/v1" || env["CODEX_HOME"] != "" {
		t.Fatalf("native context enabled CPA: %+v", env)
	}
}

func TestSessionGatewayValidation(t *testing.T) {
	valid := []ports.SessionGateway{{}, {Provider: "cpa", Model: "luna"}, {Provider: "cpa", Model: "gemini-3.8-flash-high"}}
	for _, gateway := range valid {
		if err := ValidateSessionGateway(gateway); err != nil {
			t.Fatalf("ValidateSessionGateway(%+v) = %v", gateway, err)
		}
	}
	invalid := []ports.SessionGateway{
		{Provider: "openai", Model: "gpt"},
		{Provider: "cpa", Model: ""},
		{Provider: "cpa", Model: " luna"},
		{Provider: "cpa", Model: "luna\nANTHROPIC_BASE_URL=http://evil"},
	}
	for _, gateway := range invalid {
		if ValidateSessionGateway(gateway) == nil {
			t.Fatalf("ValidateSessionGateway(%+v) accepted an invalid gateway", gateway)
		}
	}
}

func TestSessionGatewaySurvivesRestartAndPointsAgentsAtCPA(t *testing.T) {
	dataDir := t.TempDir()
	first := &Manager{dataDir: dataDir, logger: slog.Default()}
	if err := first.gateways.set(dataDir, "ses-1", ports.SessionGateway{Provider: "cpa", Model: "luna"}); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(dataDir, gatewayFileName))
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() == 0 {
		t.Fatal("gateway file is empty")
	}

	t.Setenv(EnvCodingToolsCPAKey, "cpa-local-key")
	restarted := &Manager{dataDir: dataDir, logger: slog.Default()}
	env := map[string]string{EnvCodingToolsCPAKey: "cpa-local-key", "ANTHROPIC_BASE_URL": "https://api.anthropic.com"}
	restarted.applySessionGateway(env, "ses-1", false)
	want := map[string]string{
		"ANTHROPIC_BASE_URL":   "http://127.0.0.1:8317",
		"ANTHROPIC_AUTH_TOKEN": "cpa-local-key",
		"ANTHROPIC_MODEL":      "luna",
		"OPENAI_BASE_URL":      "http://127.0.0.1:8317/v1",
		EnvCodingToolsCPAKey:   "",
		// agy's gateway mode (no Google sign-in) with its required helper model.
		"AGY_LLM_GATEWAY_URL":     "http://127.0.0.1:8317",
		"AGY_LLM_GATEWAY_API_KEY": "cpa-local-key",
		"AGY_LLM_GATEWAY_MODELS":  "luna,gemini-3.1-flash-lite-preview",
		// The same gateway as agy's sign-in when it runs as a chat (`agy acp`).
		"AGY_ACP_ENABLE_GATEWAY_AUTH": "1",
		// Codex runs from a home whose only setting is the CPA provider.
		"CODEX_HOME": filepath.Join(dataDir, "gateway-homes", "codex"),
		// Claude Code neither updates itself nor re-clones its git plugins at each launch.
		"DISABLE_AUTOUPDATER": "1",
		// Pi reaches CPA through AO's managed extension, Unreal Agent through its OpenAI provider.
		"AO_PI_GATEWAY_URL":           "http://127.0.0.1:8317/v1",
		"AO_PI_GATEWAY_API_KEY":       "cpa-local-key",
		"AO_PI_GATEWAY_MODEL":         "luna",
		"UNREAL_HARNESS_LLM_PROVIDER": "openai",
		"UNREAL_HARNESS_LLM_BASE_URL": "http://127.0.0.1:8317/v1",
		"UNREAL_HARNESS_LLM_API_KEY":  "cpa-local-key",
		"UNREAL_HARNESS_LLM_MODEL":    "luna",
	}
	if _, ok := env["AO_PI_GATEWAY_CONTEXT_WINDOW"]; ok {
		t.Fatal("a gateway without a chosen window must leave Pi's default window")
	}
	if windowed := gatewayEnv(ports.SessionGateway{Provider: "cpa", Model: "luna", ContextWindow: 272000}, "k", ""); windowed["AO_PI_GATEWAY_CONTEXT_WINDOW"] != "272000" {
		t.Fatalf("Pi window = %q, want the chat's 272000", windowed["AO_PI_GATEWAY_CONTEXT_WINDOW"])
	}
	for key, value := range want {
		if env[key] != value {
			t.Fatalf("env[%s] = %q, want %q", key, env[key], value)
		}
	}
	config, err := os.ReadFile(filepath.Join(dataDir, "gateway-homes", "codex", "config.toml"))
	if err != nil || !strings.Contains(string(config), `model_provider = "coding_tools_cpa"`) ||
		!strings.Contains(string(config), `env_key = "OPENAI_API_KEY"`) || strings.Contains(string(config), "cpa-local-key") {
		t.Fatalf("Codex gateway config = %q, %v; want the CPA provider and no key", config, err)
	}

	// A session without a gateway keeps its own provider and still never sees the key.
	plain := map[string]string{EnvCodingToolsCPAKey: "cpa-local-key"}
	restarted.applySessionGateway(plain, "ses-2", false)
	if plain[EnvCodingToolsCPAKey] != "" || plain["ANTHROPIC_BASE_URL"] != "" {
		t.Fatalf("a session without a gateway got gateway variables: %v", plain)
	}
	raw, _ := os.ReadFile(filepath.Join(dataDir, gatewayFileName))
	if string(raw) == "" || strings.Contains(string(raw), "cpa-local-key") {
		t.Fatal("the gateway file must not contain the key")
	}
}

// An app whose CPA listens on another loopback port (Coding Agent beside Coding Tools: 8327)
// sends every harness there, the Codex home included, and a Codex home written for 8317
// earlier is rewritten.
func TestSessionGatewayFollowsTheAppsCPAPort(t *testing.T) {
	dataDir := t.TempDir()
	m := &Manager{dataDir: dataDir, logger: slog.Default()}
	if err := m.gateways.set(dataDir, "ses-1", ports.SessionGateway{Provider: "cpa", Model: "luna"}); err != nil {
		t.Fatal(err)
	}
	t.Setenv(EnvCodingToolsCPAKey, "cpa-local-key")
	if _, err := prepareCodexGatewayHome(dataDir); err != nil {
		t.Fatal(err)
	}
	t.Setenv(ports.EnvCPAGatewayPort, "8327")
	env := map[string]string{}
	m.applySessionGateway(env, "ses-1", false)
	for key, want := range map[string]string{
		"ANTHROPIC_BASE_URL":          "http://127.0.0.1:8327",
		"OPENAI_BASE_URL":             "http://127.0.0.1:8327/v1",
		"AGY_LLM_GATEWAY_URL":         "http://127.0.0.1:8327",
		"AO_PI_GATEWAY_URL":           "http://127.0.0.1:8327/v1",
		"UNREAL_HARNESS_LLM_BASE_URL": "http://127.0.0.1:8327/v1",
	} {
		if env[key] != want {
			t.Fatalf("env[%s] = %q, want %q", key, env[key], want)
		}
	}
	config, err := os.ReadFile(filepath.Join(dataDir, "gateway-homes", "codex", "config.toml"))
	if err != nil || !strings.Contains(string(config), `base_url = "http://127.0.0.1:8327/v1"`) {
		t.Fatalf("Codex gateway config = %q, %v; want CPA on 8327", config, err)
	}
}

// A CPA gateway model on Claude Code is served by the gateway, so Claude's own model catalog
// (stale here, as it is without AO's ACP runtime) must not reject it.
func TestGatewayModelSkipsTheAgentsOwnModelCatalog(t *testing.T) {
	calls := 0
	m := &Manager{modelCatalog: tuningCatalog{calls: &calls, catalog: ports.AgentModelCatalog{Stale: true,
		Models: []ports.AgentModelInfo{{ID: "sonnet", Efforts: []string{"high"}}}}}}
	project := domain.ProjectConfig{Worker: domain.RoleOverride{AgentConfig: domain.AgentConfig{Effort: "high"}}}
	gateway := ports.SpawnConfig{
		ProjectID: "p", Kind: domain.KindWorker, Harness: domain.HarnessClaudeCode,
		AgentConfig: ports.AgentConfig{Model: "gemini-3.8-flash-high"},
		Gateway:     ports.SessionGateway{Provider: GatewayProviderCPA, Model: "gemini-3.8-flash-high"},
	}
	resolved, err := m.resolveAgentConfig(context.Background(), gateway, project)
	if err != nil || resolved.Model != "gemini-3.8-flash-high" || resolved.Effort != "" || calls != 0 {
		t.Fatalf("gateway model = %#v, %v (catalog calls %d)", resolved, err, calls)
	}
	// Without the gateway the same model is still checked against Claude's catalog.
	gateway.Gateway = ports.SessionGateway{}
	if _, err := m.resolveAgentConfig(context.Background(), gateway, project); !errors.Is(err, ports.ErrModelCapabilitiesUnavailable) {
		t.Fatalf("non-gateway error = %v, want ErrModelCapabilitiesUnavailable", err)
	}
}
