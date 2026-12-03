package agent

import "strings"

// The receptionist does not spawn a daemon child, so cfg.Env is not inherited.
// Put the non-secret daemon task context in the prompt the existing worker
// already executes. A per-command prefix also works across independent shells.
// Credentials stay in task_token, never in model-visible command prefixes.
func museappTaskPrompt(prompt string, env map[string]string, opts ExecOptions, goos string) string {
	cliPath := env["CODEOPC_CLI_PATH"]
	if cliPath == "" {
		return prompt // Standalone Backend callers need not use the CodeOPC CLI.
	}
	keys := []string{
		"CODEOPC_CLI_PATH", "CODEOPC_DAEMON_PORT", "CODEOPC_TASK_ID",
		"CODEOPC_AGENT_ID", "CODEOPC_AGENT_NAME", "CODEOPC_TASK_SLOT",
		"CODEOPC_TASK_CONFIG_ROOT", "CODEOPC_TASK_WORKSPACES_ROOT",
		"CODEOPC_AUTOPILOT_ID", "CODEOPC_AUTOPILOT_RUN_ID",
		"CODEOPC_QUICK_CREATE_TASK_ID", "CODEOPC_QUICK_CREATE_ATTACHMENT_IDS",
		"CODEOPC_QUICK_CREATE_DEFAULT_ASSIGNEE_TYPE", "CODEOPC_QUICK_CREATE_DEFAULT_ASSIGNEE_ID",
	}
	values := make(map[string]string, len(keys)+2)
	for _, key := range keys {
		if value := env[key]; value != "" {
			values[key] = value
		}
	}
	keys = append(keys, "CODEOPC_SERVER_URL", "CODEOPC_WORKSPACE_ID")
	values["CODEOPC_SERVER_URL"] = opts.MulticaServerURL
	values["CODEOPC_WORKSPACE_ID"] = opts.MulticaWorkspaceID
	var command strings.Builder
	if goos == "windows" {
		command.WriteString("& { ")
		for _, key := range keys {
			if value := values[key]; value != "" {
				command.WriteString("$env:" + key + " = " + powerShellQuote(value) + "; ")
			}
		}
		command.WriteString("& " + powerShellQuote(cliPath) + " @args }")
	} else {
		command.WriteString("env")
		for _, key := range keys {
			if value := values[key]; value != "" {
				command.WriteString(" " + shellQuote(key+"="+value))
			}
		}
		command.WriteString(" " + shellQuote(cliPath))
	}
	return "[CodeOPC task CLI environment]\n" +
		"For every CodeOPC CLI command in the task or AGENTS.md, including commands shown as codeopc or $CODEOPC_CLI_PATH, use the following prefix and append the original command arguments. Use it on every invocation, even in a new shell. The daemon and worker share these paths.\n\n" +
		"```\n" + command.String() + "\n```\n\n" +
		"In each shell invocation, set CODEOPC_TOKEN from this task's request.json task_token as instructed by the receptionist worker setup; do not rely on an earlier shell's exports. Never substitute an owner credential or an installed CLI for this task's credential and CLI.\n\n" + prompt
}
