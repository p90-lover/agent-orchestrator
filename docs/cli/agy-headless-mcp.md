# Local Antigravity CLI task tool

An MCP host can start this helper as a local stdio subprocess:

    ao agent agy-headless-mcp --cwd /absolute/path/to/worktree --use-cli-permissions

The host controls the fixed working directory and task timeout (`--timeout`,
default 10 minutes). To pin a model, supply `--model <slug>` with an exact slug
from `agy models`. The server passes that slug to the CLI and requires the
CLI's `init.model` to match it. An unsupported, missing, or mismatched model
fails the task without falling back. If no model is pinned, the CLI chooses the
model under its usual configuration, and the result does not report a model.
Start it only for a trusted worktree under the same OS user that has already
signed in to the installed Antigravity CLI. Without `--agy-executable`, the
helper discovers the installed CLI normally (including a native `agy.exe`
on Windows). For a fixed installation, pass `--agy-executable <path>` with
the canonical absolute path to the regular native `agy` or `antigravity`
binary (`.exe` on Windows). This path must have no symlinks and must not
name a shell or command script. The helper checks the pin at startup and
before launches; if it is missing, replaced, or invalid, it fails without
searching for another executable. The host is responsible for trusting the
installation, and MCP requests cannot change the pin. The helper does not log
in, switch accounts, copy credentials, or open a network listener.

After normal MCP initialization, `tools/list` advertises one tool,
`run_agy_task`. Call it with `{"prompt":"Describe the task"}` (up to 8 KiB).
One call launches one stock `agy -p` task. It runs under Antigravity CLI's
own tool permissions and can act on the workspace. Approval prompts cannot
be answered over this tool; the CLI can skip denied actions and still
produce a response.

The result contains the final answer as MCP text and exposes
`transport`, `runId`, `conversationId`, `status`, and `response` as structured
content, plus `model` when a configured slug was verified. The success result is tied to an actual print-mode subprocess.
Concurrent calls are rejected rather than queued. A failed or cancelled call
does not produce a success result, and the adapter does not retry it.

Hosts can set a unique `_meta.progressToken` on `tools/call`. After the CLI
initializes and any configured model is verified, the server echoes that token
in a single `notifications/progress` message with `progress: 1` and
`message: "agy-print started"`. This signals a verified start, and only the
correlated final result indicates completion.

This is a standalone stdio endpoint. It does not configure CPA, register
itself in Provider Manager, or change the existing Antigravity ACP route.
