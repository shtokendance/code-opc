package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestResolveBackend_Builtin(t *testing.T) {
	backend, err := ResolveBackend("builtin", Config{})
	if err != nil {
		t.Fatalf("ResolveBackend(builtin) failed: %v", err)
	}
	if _, ok := backend.(*builtinBackend); !ok {
		t.Fatalf("expected *builtinBackend, got %T", backend)
	}
}

func TestBuiltinBackend_ToolLoopAndPlatformLLMConfig(t *testing.T) {
	workdir := t.TempDir()
	if err := os.WriteFile(filepath.Join(workdir, "hello.txt"), []byte("hello world"), 0o644); err != nil {
		t.Fatal(err)
	}

	var chatCalls atomic.Int32
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/integration/v1/llm/models":
			if got := r.Header.Get("Authorization"); got != "Bearer user-jwt-xyz" {
				t.Fatalf("unexpected auth header: %q", got)
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"configured": true,
				"models": []map[string]any{
					{
						"id":         "m1",
						"model_name": "test-model",
						"base_url":   srv.URL + "/v1",
						"api_key":    "sk-test",
						"is_default": true,
					},
				},
			})
		case "/v1/chat/completions":
			n := chatCalls.Add(1)
			w.Header().Set("Content-Type", "text/event-stream")
			if n == 1 {
				fmt.Fprintf(w, "data: %s\n\n", `{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"hello.txt\"}"}}]}}]}`)
				fmt.Fprintf(w, "data: %s\n\n", `{"usage":{"prompt_tokens":10,"completion_tokens":5}}`)
				fmt.Fprint(w, "data: [DONE]\n\n")
				return
			}
			fmt.Fprintf(w, "data: %s\n\n", `{"choices":[{"delta":{"content":"The file says hello world."}}]}`)
			fmt.Fprintf(w, "data: %s\n\n", `{"usage":{"prompt_tokens":20,"completion_tokens":6}}`)
			fmt.Fprint(w, "data: [DONE]\n\n")
		default:
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
	}))
	defer srv.Close()

	backend, err := ResolveBackend("builtin", Config{
		Env: map[string]string{
			"CODEOPC_PLATFORM_URL": srv.URL,
			"CODEOPC_USER_TOKEN":   "user-jwt-xyz",
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	sess, err := backend.Execute(context.Background(), "Read hello.txt", ExecOptions{Cwd: workdir})
	if err != nil {
		t.Fatal(err)
	}

	var sawToolUse, sawToolResult bool
	for msg := range sess.Messages {
		if msg.Type == MessageToolUse && msg.Tool == "read_file" {
			sawToolUse = true
		}
		if msg.Type == MessageToolResult && strings.Contains(msg.Output, "hello world") {
			sawToolResult = true
		}
	}

	res := <-sess.Result
	if res.Status != "completed" {
		t.Fatalf("expected completed, got %s (err=%s)", res.Status, res.Error)
	}
	if !sawToolUse || !sawToolResult {
		t.Fatalf("expected tool use and result, got use=%v result=%v", sawToolUse, sawToolResult)
	}
	if res.Output != "The file says hello world." {
		t.Fatalf("unexpected output: %q", res.Output)
	}
	if res.Usage["test-model"].InputTokens != 30 || res.Usage["test-model"].OutputTokens != 11 {
		t.Fatalf("unexpected usage: %+v", res.Usage)
	}
}

func TestListModels_Builtin(t *testing.T) {
	t.Setenv("CODEOPC_USER_TOKEN", "")
	cat, err := ListModels(context.Background(), "builtin", Command{})
	if err != nil {
		t.Fatalf("expected empty catalog without error, got: %v", err)
	}
	if len(cat.Models) != 0 {
		t.Fatalf("expected 0 models without token, got %d", len(cat.Models))
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/integration/v1/llm/models" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer tok-123" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"configured":true,"provider_name":"Platform","models":[{"id":"m1","model_name":"deepseek-chat","name":"DeepSeek Chat","is_default":true},{"id":"m2","model_name":"gpt-4o","name":"GPT-4o"}]}`))
	}))
	defer srv.Close()

	discovered, err := DiscoverBuiltinModels(context.Background(), srv.URL, "tok-123")
	if err != nil {
		t.Fatalf("DiscoverBuiltinModels error: %v", err)
	}
	if len(discovered.Models) != 2 {
		t.Fatalf("expected 2 models, got %d", len(discovered.Models))
	}
	if discovered.Models[0].ID != "deepseek-chat" || !discovered.Models[0].Default || discovered.Models[0].Provider != "Platform" {
		t.Fatalf("unexpected first model: %+v", discovered.Models[0])
	}
}
