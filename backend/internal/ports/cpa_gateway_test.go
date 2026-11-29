package ports

import "testing"

func TestCPAGatewayBaseURLFollowsTheAppsLoopbackPort(t *testing.T) {
	cases := map[string]string{
		"":                 DefaultCPAGatewayBaseURL,
		"8327":             "http://127.0.0.1:8327",
		" 8327 ":           "http://127.0.0.1:8327",
		"8317":             DefaultCPAGatewayBaseURL,
		"80":               DefaultCPAGatewayBaseURL,
		"65536":            DefaultCPAGatewayBaseURL,
		"-1":               DefaultCPAGatewayBaseURL,
		"8327x":            DefaultCPAGatewayBaseURL,
		"http://evil:8327": DefaultCPAGatewayBaseURL,
	}
	for value, want := range cases {
		t.Setenv(EnvCPAGatewayPort, value)
		if got := CPAGatewayBaseURL(); got != want {
			t.Errorf("%s=%q: CPAGatewayBaseURL() = %q, want %q", EnvCPAGatewayPort, value, got, want)
		}
	}
}
