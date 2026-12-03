package agent

import (
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestMuseAppTaskPromptRunsCLIWithTaskContext(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell execution")
	}
	cliPath := filepath.Join(t.TempDir(), "task cli's binary")
	script := "#!/bin/sh\nprintf '%s\\n' \"$CODEOPC_DAEMON_PORT\" \"$CODEOPC_TASK_ID\" \"$CODEOPC_AGENT_NAME\" \"$CODEOPC_TASK_CONFIG_ROOT\" \"$CODEOPC_SERVER_URL\" \"$CODEOPC_WORKSPACE_ID\" \"$CODEOPC_TOKEN\" \"$*\"\n"
	writeTestExecutable(t, cliPath, []byte(script))
	env := map[string]string{
		"CODEOPC_CLI_PATH": cliPath, "CODEOPC_DAEMON_PORT": "12345",
		"CODEOPC_TASK_ID": "task-current", "CODEOPC_AGENT_NAME": "Muse's agent $(exit 99); literal",
		"CODEOPC_TASK_CONFIG_ROOT": filepath.Join(t.TempDir(), "task's config"),
		"CODEOPC_MUSEAPP_ENDPOINT": "http://untrusted.invalid", "CODEOPC_MUSEAPP_TOKEN": "private-receptionist-token",
		"CODEOPC_TOKEN": "private-config-token", "OTHER_SECRET": "private-custom-secret",
	}
	opts := ExecOptions{TaskToken: "private-task-token", MulticaServerURL: "http://127.0.0.1:8080", MulticaWorkspaceID: "ws-current"}
	prompt := museappTaskPrompt("check out the repository", env, opts, "linux")
	for _, secret := range []string{opts.TaskToken, env["CODEOPC_TOKEN"], env["CODEOPC_MUSEAPP_TOKEN"], env["OTHER_SECRET"], env["CODEOPC_MUSEAPP_ENDPOINT"]} {
		if strings.Contains(prompt, secret) {
			t.Fatal("credential or unapproved config leaked into task prompt")
		}
	}
	_, rest, ok := strings.Cut(prompt, "```\n")
	if !ok {
		t.Fatal("missing CLI prefix")
	}
	prefix, _, ok := strings.Cut(rest, "\n```")
	if !ok {
		t.Fatal("unterminated CLI prefix")
	}
	cmd := exec.Command("sh", "-c", prefix+" repo checkout https://example.invalid/repo.git")
	cmd.Env = []string{"PATH=/usr/bin:/bin", "CODEOPC_TOKEN=mat_current_task"}
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("task CLI: %v: %s", err, output)
	}
	want := strings.Join([]string{env["CODEOPC_DAEMON_PORT"], env["CODEOPC_TASK_ID"], env["CODEOPC_AGENT_NAME"], env["CODEOPC_TASK_CONFIG_ROOT"], opts.MulticaServerURL, opts.MulticaWorkspaceID, "mat_current_task", "repo checkout https://example.invalid/repo.git", ""}, "\n")
	if string(output) != want {
		t.Fatalf("task CLI environment = %q, want %q", output, want)
	}
}

func TestMuseAppTaskPromptPowerShellContext(t *testing.T) {
	prompt := museappTaskPrompt("task", map[string]string{"CODEOPC_CLI_PATH": `C:\User's Files\codeopc.exe`, "CODEOPC_DAEMON_PORT": "19514"}, ExecOptions{}, "windows")
	if !strings.Contains(prompt, `$env:CODEOPC_DAEMON_PORT = '19514'`) || !strings.Contains(prompt, `& 'C:\User''s Files\codeopc.exe' @args }`) {
		t.Fatalf("missing quoted PowerShell context: %s", prompt)
	}
}
