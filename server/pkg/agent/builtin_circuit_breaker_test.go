package agent

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestBuiltinCircuitBreaker_StopsRepeatedFailingToolCalls(t *testing.T) {
	t.Parallel()

	var llmCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := llmCalls.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")

		var req struct {
			Tools []any `json:"tools"`
		}
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &req)

		// When wrapUpHistory runs without tools, return final explanation.
		if len(req.Tools) == 0 {
			_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Tool failed repeatedly; stopped.\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
			return
		}

		// Otherwise keep requesting the same unknown/failing tool.
		chunk := map[string]any{
			"choices": []any{
				map[string]any{
					"delta": map[string]any{
						"tool_calls": []any{
							map[string]any{
								"index": 0,
								"id":    "call_" + string(rune('0'+n)),
								"type":  "function",
								"function": map[string]any{
									"name":      "nonexistent_lookup_tool",
									"arguments": "{}",
								},
							},
						},
					},
					"finish_reason": "tool_calls",
				},
			},
		}
		b, _ := json.Marshal(chunk)
		_, _ = io.WriteString(w, "data: "+string(b)+"\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()

	b := &builtinBackend{
		cfg: Config{
			Env: map[string]string{
				"CODEOPC_BUILTIN_LLM_BASE_URL": srv.URL,
				"CODEOPC_BUILTIN_LLM_API_KEY":  "test-key",
				"CODEOPC_BUILTIN_LLM_MODEL":    "test-model",
			},
		},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	sess, err := b.Execute(ctx, "查下我的员工信息", ExecOptions{
		Cwd:      t.TempDir(),
		MaxTurns: 20,
	})
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}

	var toolResults []string
	for msg := range sess.Messages {
		if msg.Type == MessageToolResult {
			toolResults = append(toolResults, msg.Output)
		}
	}
	res := <-sess.Result
	if res.Status != "completed" || !strings.Contains(res.Output, "stopped") {
		t.Fatalf("unexpected result: %+v", res)
	}
	// Should break after 3 consecutive all-error turns (instead of running 20 turns),
	// and the 3rd call should hit the per-tool circuit breaker message.
	if len(toolResults) != 3 {
		t.Fatalf("expected 3 tool results before circuit breaker exit, got %d (%v)", len(toolResults), toolResults)
	}
	if !strings.Contains(toolResults[2], "failed repeatedly") {
		t.Fatalf("expected 3rd tool result to hit per-tool circuit breaker, got %q", toolResults[2])
	}
}

func TestShortMCPCollisionName(t *testing.T) {
	t.Parallel()
	server := "enterprise-da8f1272-f6f7-428d-bc60-58497d1726ff-540fcea8c4f8b91f"
	got := shortMCPCollisionName(server, "add_comment")
	if !strings.HasPrefix(got, "mcp_") || !strings.HasSuffix(got, "_add_comment") {
		t.Fatalf("unexpected collision name: %q", got)
	}
	if strings.Contains(got, "enterprise-") {
		t.Fatalf("collision name should not contain opaque enterprise- prefix: %q", got)
	}
	if len(got) > 64 {
		t.Fatalf("collision name exceeds 64 chars: %d", len(got))
	}

	longTool := strings.Repeat("a", 80)
	gotLong := shortMCPCollisionName(server, longTool)
	if len(gotLong) > 64 {
		t.Fatalf("long collision name exceeds 64 chars: %d", len(gotLong))
	}
}
