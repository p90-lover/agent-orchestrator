package ports

import (
	"os"
	"strconv"
	"strings"
)

// DefaultCPAGatewayBaseURL is Coding Tools' CPA on its managed loopback port.
const DefaultCPAGatewayBaseURL = "http://127.0.0.1:8317"

// EnvCPAGatewayPort names the loopback port of the CPA the daemon's gateway
// sessions use, when the app that runs AO keeps its CPA somewhere other than
// 8317. Coding Agent beside Coding Tools runs its own CPA on 8327: with the
// port fixed at 8317, its chats reached whichever CPA held 8317 (a Coding Tools
// CPA left running after that app quit, 2026-11-29) and were refused with
// "Invalid API key".
const EnvCPAGatewayPort = "CODING_TOOLS_CPA_GATEWAY_PORT"

// CPAGatewayBaseURL is where a gateway session's agent reaches the local CPA
// proxy (session_manager.gatewayEnv). Chat drivers recognise a gateway session
// by it. Only a port is taken from the environment, never a host: the gateway
// key goes wherever this points, so it stays on loopback.
func CPAGatewayBaseURL() string {
	port, err := strconv.Atoi(strings.TrimSpace(os.Getenv(EnvCPAGatewayPort)))
	if err != nil || port <= 1024 || port > 65535 {
		return DefaultCPAGatewayBaseURL
	}
	return "http://127.0.0.1:" + strconv.Itoa(port)
}
