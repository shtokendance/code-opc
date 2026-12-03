package agent

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFakeAntigravityACP(t *testing.T, argsFile, reqFile string) string {
	t.Helper()
	dir := t.TempDir()
	scriptPath := filepath.Join(dir, "agy")
	script := `#!/bin/sh
printf '%s\n' "$@" > "` + argsFile + `"
if [ "$1" = "models" ]; then
  echo "gemini-4-hydrogen-high"
  exit 0
fi
if [ "$1" != "acp" ]; then
  echo '{"conversation_id":"conv-p","step_index":0,"state":"done","step_type":"agent_response","text_delta":"print-ok"}'
  exit 0
fi
while IFS= read -r line; do
  printf '%s\n' "$line" >> "` + reqFile + `"
  id=$(echo "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"method":"initialize"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1,"agentCapabilities":{"loadSession":true}}}\n' "$id"
      ;;
    *'"method":"session/new"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"ses_agy_new"}}\n' "$id"
      ;;
    *'"method":"session/load"'*)
      if echo "$line" | grep -q 'missing-session'; then
        printf '{"jsonrpc":"2.0","id":%s,"error":{"code":-32602,"message":"Session not found: missing-session"}}\n' "$id"
      else
        printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"ses_agy_resumed"}}\n' "$id"
      fi
      ;;
    *'"method":"session/set_model"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{}}\n' "$id"
      ;;
    *'"method":"session/prompt"'*)
      printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses_agy_new","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"acp-ok"}}}}\n'
      printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn","usage":{"inputTokens":10,"outputTokens":2,"totalTokens":12}}}\n' "$id"
      ;;
  esac
done
`
	if err := os.WriteFile(scriptPath, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake agy: %v", err)
	}
	return scriptPath
}

func TestAntigravityACPWithMcpConfig(t *testing.T) {
	dir := t.TempDir()
	argsFile := filepath.Join(dir, "args.txt")
	reqFile := filepath.Join(dir, "reqs.jsonl")
	script := writeFakeAntigravityACP(t, argsFile, reqFile)

	b := &antigravityBackend{cfg: Config{ExecutablePath: script, Logger: slog.Default()}}
	sess, err := b.Execute(context.Background(), "open browser", ExecOptions{
		Cwd:       dir,
		McpConfig: json.RawMessage(`{"mcpServers":{"codeopc":{"command":"codeopc","args":["mcp"]}}}`),
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	for range sess.Messages {
	}
	res := <-sess.Result
	if res.Status != "completed" {
		t.Fatalf("Status = %q (err=%q), want completed", res.Status, res.Error)
	}
	if res.SessionID != "ses_agy_new" {
		t.Fatalf("SessionID = %q, want ses_agy_new", res.SessionID)
	}
	if res.Output != "acp-ok" {
		t.Fatalf("Output = %q, want acp-ok", res.Output)
	}

	argsData, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatalf("read args: %v", err)
	}
	argsLines := strings.Split(strings.TrimSpace(string(argsData)), "\n")
	if len(argsLines) < 2 || argsLines[0] != "acp" || argsLines[1] != "--dangerously-skip-permissions" {
		t.Fatalf("unexpected args: %v", argsLines)
	}

	reqData, err := os.ReadFile(reqFile)
	if err != nil {
		t.Fatalf("read reqs: %v", err)
	}
	reqs := string(reqData)
	if !strings.Contains(reqs, `"method":"session/new"`) || !strings.Contains(reqs, `"codeopc"`) {
		t.Fatalf("expected session/new with codeopc mcpServer, got:\n%s", reqs)
	}
}

func TestAntigravityACPResumeRejected(t *testing.T) {
	dir := t.TempDir()
	argsFile := filepath.Join(dir, "args.txt")
	reqFile := filepath.Join(dir, "reqs.jsonl")
	script := writeFakeAntigravityACP(t, argsFile, reqFile)

	b := &antigravityBackend{cfg: Config{ExecutablePath: script, Logger: slog.Default()}}
	sess, err := b.Execute(context.Background(), "continue", ExecOptions{
		Cwd:             dir,
		ResumeSessionID: "missing-session",
		McpConfig:       json.RawMessage(`{"mcpServers":{"codeopc":{"command":"codeopc","args":["mcp"]}}}`),
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	for range sess.Messages {
	}
	res := <-sess.Result
	if res.Status != "failed" || !res.ResumeRejected {
		t.Fatalf("got Status=%q ResumeRejected=%v, want failed + ResumeRejected=true", res.Status, res.ResumeRejected)
	}
}

func TestAntigravityWithoutMcpConfigUsesPrintMode(t *testing.T) {
	dir := t.TempDir()
	argsFile := filepath.Join(dir, "args.txt")
	reqFile := filepath.Join(dir, "reqs.jsonl")
	script := writeFakeAntigravityACP(t, argsFile, reqFile)

	b := &antigravityBackend{cfg: Config{ExecutablePath: script, Logger: slog.Default()}}
	sess, err := b.Execute(context.Background(), "hello", ExecOptions{
		Cwd: dir,
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	for range sess.Messages {
	}
	res := <-sess.Result
	if res.Status != "completed" {
		t.Fatalf("Status = %q (err=%q), want completed", res.Status, res.Error)
	}
	argsData, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatalf("read args: %v", err)
	}
	if !strings.Contains(string(argsData), "-p\n") {
		t.Fatalf("expected -p mode when McpConfig is empty, got:\n%s", string(argsData))
	}
}
