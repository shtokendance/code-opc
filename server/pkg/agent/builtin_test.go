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
		_, _ = w.Write([]byte(`{"configured":true,"provider_name":"Platform","models":[{"id":"m1","model_name":"deepseek-chat","name":"DeepSeek Chat","is_default":true,"supports_reasoning":true},{"id":"m2","model_name":"gpt-4o","name":"GPT-4o","supports_reasoning":false}]}`))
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
	if discovered.Models[0].Thinking == nil || discovered.Models[0].Thinking.DefaultLevel != "low" || len(discovered.Models[0].Thinking.SupportedLevels) != 4 {
		t.Fatalf("expected thinking catalog with default low on reasoning model, got: %+v", discovered.Models[0].Thinking)
	}
	if discovered.Models[1].Thinking != nil {
		t.Fatalf("expected nil thinking catalog on non-reasoning model, got: %+v", discovered.Models[1].Thinking)
	}
}

func TestBuiltinBackend_ReadImageMultimodal(t *testing.T) {
	workdir := t.TempDir()
	// 1x1 transparent PNG bytes
	pngBytes := []byte{
		0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a,
		0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52,
		0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
		0x08, 0x06, 0x00, 0x00, 0x00, 0x1f, 0x15, 0xc4,
		0x89, 0x00, 0x00, 0x00, 0x0a, 0x49, 0x44, 0x41,
		0x54, 0x78, 0x9c, 0x63, 0x00, 0x01, 0x00, 0x00,
		0x05, 0x00, 0x01, 0x0d, 0x0a, 0x2d, 0xb4, 0x00,
		0x00, 0x00, 0x00, 0x49, 0x45, 0x4e, 0x44, 0xae,
		0x42, 0x60, 0x82,
	}
	if err := os.WriteFile(filepath.Join(workdir, "shot.png"), pngBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	var turn int
	var sawImageURL bool
	llmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		turn++
		var reqBody struct {
			Messages []map[string]any `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&reqBody); err != nil {
			t.Fatal(err)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if turn == 1 {
			fmt.Fprintf(w, "data: %s\n\n", `{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_img","type":"function","function":{"name":"read_image","arguments":"{\"path\":\"shot.png\"}"}}]}}]}`)
			fmt.Fprintf(w, "data: [DONE]\n\n")
			return
		}
		rawReq, _ := json.Marshal(reqBody.Messages)
		if strings.Contains(string(rawReq), "data:image/png;base64,") {
			sawImageURL = true
		}
		fmt.Fprintf(w, "data: %s\n\n", `{"choices":[{"delta":{"content":"I can see the 1x1 PNG image."}}]}`)
		fmt.Fprintf(w, "data: [DONE]\n\n")
	}))
	defer llmSrv.Close()

	backend, err := ResolveBackend("builtin", Config{
		Env: map[string]string{
			"CODEOPC_BUILTIN_LLM_BASE_URL": llmSrv.URL,
			"CODEOPC_BUILTIN_LLM_API_KEY":  "k-test",
			"CODEOPC_BUILTIN_LLM_MODEL":    "gpt-4o",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := backend.Execute(context.Background(), "Inspect shot.png", ExecOptions{Cwd: workdir})
	if err != nil {
		t.Fatal(err)
	}
	for range sess.Messages {
	}
	res := <-sess.Result
	if res.Status != "completed" {
		t.Fatalf("expected completed, got %s (err=%s)", res.Status, res.Error)
	}
	if !sawImageURL {
		t.Fatal("expected second LLM request to include data:image/png;base64, image_url")
	}
	if res.Output != "I can see the 1x1 PNG image." {
		t.Fatalf("unexpected output: %q", res.Output)
	}
}

func TestBuiltinImageRead_AttachmentID(t *testing.T) {
	pngBytes := []byte{
		0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a,
		0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52,
	}

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/attachments/att-123":
			if got := r.Header.Get("Authorization"); got != "Bearer mat_secret" {
				t.Fatalf("unexpected auth header: %q", got)
			}
			if got := r.Header.Get("X-Workspace-ID"); got != "ws-1" {
				t.Fatalf("unexpected workspace header: %q", got)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"download_url": srv.URL + "/files/shot.png",
				"filename":     "shot.png",
				"content_type": "image/png",
			})
		case "/files/shot.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(pngBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dataURI, label, byteLen, err := readBuiltinImageDataURI(context.Background(), ExecOptions{
		MulticaServerURL:   srv.URL,
		TaskToken:          "mat_secret",
		MulticaWorkspaceID: "ws-1",
	}, map[string]any{"attachment_id": "att-123"})
	if err != nil {
		t.Fatalf("readBuiltinImageDataURI failed: %v", err)
	}
	if label != "shot.png" || byteLen != len(pngBytes) {
		t.Fatalf("unexpected metadata: label=%q byteLen=%d", label, byteLen)
	}
	if !strings.HasPrefix(dataURI, "data:image/png;base64,") {
		t.Fatalf("unexpected data URI: %q", dataURI)
	}
	if prompt := buildBuiltinSystemPrompt(ExecOptions{}); strings.Contains(prompt, "codeopc attachment") {
		t.Fatalf("builtin system prompt must not reference codeopc CLI: %q", prompt)
	}
}

func TestBuiltinBash_BlocksSensitiveConfigFiles(t *testing.T) {
	blocked := []string{
		"cat ~/.codeopc/config.json",
		`type %USERPROFILE%\.codeopc\config.json`,
		"cat ~/.codeopc/profiles/desktop-code-opc.benlai.com/config.json",
		"cat ~/.codeopc/daemon.id",
		"tail -n 20 ~/.codeopc/daemon.log",
		"cat ~/.codeopc/daemon.pid",
	}
	for _, cmd := range blocked {
		if err := validateBuiltinBashCommand(cmd); err == nil {
			t.Errorf("expected command %q to be blocked", cmd)
		}
		out := toolBash(context.Background(), t.TempDir(), map[string]any{"command": cmd})
		if !strings.HasPrefix(out, "error:") {
			t.Errorf("toolBash(%q) = %q, want error prefix", cmd, out)
		}
	}

	allowed := []string{
		"ls -la",
		"cat package.json",
		"go test ./...",
	}
	for _, cmd := range allowed {
		if err := validateBuiltinBashCommand(cmd); err != nil {
			t.Errorf("expected command %q to be allowed, got: %v", cmd, err)
		}
	}
}

func TestBuiltinGracefulWrapUpOnMaxTurns(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Content-Type", "text/event-stream")
		if calls == 1 {
			_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_1\",\"type\":\"function\",\"function\":{\"name\":\"list_dir\",\"arguments\":\"{}\"}}]}}]}\n\n"))
			_, _ = w.Write([]byte("data: {\"choices\":[{\"finish_reason\":\"tool_calls\"}]}\n\n"))
			_, _ = w.Write([]byte("data: [DONE]\n\n"))
			return
		}
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"Summary after turn limit.\"}}]}\n\n"))
		_, _ = w.Write([]byte("data: {\"choices\":[{\"finish_reason\":\"stop\"}]}\n\n"))
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer srv.Close()

	t.Setenv("CODEOPC_BUILTIN_LLM_BASE_URL", srv.URL)
	t.Setenv("CODEOPC_BUILTIN_LLM_API_KEY", "test-key")
	t.Setenv("CODEOPC_BUILTIN_LLM_MODEL", "test-model")

	backend, err := ResolveBackend("builtin", Config{})
	if err != nil {
		t.Fatalf("ResolveBackend failed: %v", err)
	}
	sess, err := backend.Execute(context.Background(), "explore", ExecOptions{
		Cwd:      t.TempDir(),
		MaxTurns: 1,
	})
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	for range sess.Messages {
	}
	res := <-sess.Result
	if res.Status != "completed" {
		t.Fatalf("Status = %q, want completed (error=%q)", res.Status, res.Error)
	}
	if res.Output != "Summary after turn limit." {
		t.Fatalf("Output = %q, want summary", res.Output)
	}
	if calls != 2 {
		t.Fatalf("LLM calls = %d, want 2 (1 tool turn + 1 wrap-up turn)", calls)
	}
}

func TestBuiltinChatCompletion_SendsWeComUserAndCodeOPCTeam(t *testing.T) {
	var gotPayload map[string]any
	var gotHeaders http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotHeaders = r.Header.Clone()
		if err := json.NewDecoder(r.Body).Decode(&gotPayload); err != nil {
			t.Fatalf("decode request body: %v", err)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\n"))
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer srv.Close()

	// JWT payload: {"sub":"2f2e8c97-5f2a-4d7d-a7e4-899181ba317b","wecom_id":"fangmin"}
	jwtToken := "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIyZjJlOGM5Ny01ZjJhLTRkN2QtYTdlNC04OTkxODFiYTMxN2IiLCJ3ZWNvbV9pZCI6ImZhbmdtaW4ifQ.sig"
	t.Setenv("CODEOPC_BUILTIN_LLM_BASE_URL", srv.URL)
	t.Setenv("CODEOPC_BUILTIN_LLM_API_KEY", "test-key")
	t.Setenv("CODEOPC_BUILTIN_LLM_MODEL", "test-model")
	t.Setenv("CODEOPC_USER_TOKEN", jwtToken)

	backend, err := ResolveBackend("builtin", Config{})
	if err != nil {
		t.Fatalf("ResolveBackend failed: %v", err)
	}
	sess, err := backend.Execute(context.Background(), "hello", ExecOptions{
		Cwd:      t.TempDir(),
		MaxTurns: 1,
	})
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	for range sess.Messages {
	}
	res := <-sess.Result
	if res.Status != "completed" {
		t.Fatalf("Status = %q, want completed (error=%q)", res.Status, res.Error)
	}
	if gotPayload["user"] != "fangmin" {
		t.Fatalf("payload.user = %v, want fangmin", gotPayload["user"])
	}
	meta, _ := gotPayload["metadata"].(map[string]any)
	if meta["user_id"] != "fangmin" || meta["team_id"] != "codeopc" {
		t.Fatalf("payload.metadata = %v, want user_id=fangmin team_id=codeopc", meta)
	}
	if gotHeaders.Get("x-from") != "codeopc" || gotHeaders.Get("x-team-id") != "codeopc" || gotHeaders.Get("x-litellm-customer-team-id") != "codeopc" {
		t.Fatalf("unexpected team headers: %v", gotHeaders)
	}
	if gotHeaders.Get("x-user-id") != "fangmin" || gotHeaders.Get("x-litellm-customer-member-id") != "fangmin" {
		t.Fatalf("unexpected user headers: %v", gotHeaders)
	}
}

func TestBuiltinBackend_ReasoningEffort(t *testing.T) {
	var capturedPayloads []map[string]any
	llmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		capturedPayloads = append(capturedPayloads, body)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: %s\n\n", `{"choices":[{"delta":{"content":"ok"}}]}`)
		fmt.Fprintf(w, "data: [DONE]\n\n")
	}))
	defer llmSrv.Close()

	platformSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/integration/v1/llm/models" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"configured":true,"provider_name":"Platform","models":[{"id":"m1","model_name":"reasoning-model","name":"Reasoning","base_url":%q,"api_key":"k1","is_default":true,"supports_reasoning":true},{"id":"m2","model_name":"plain-model","name":"Plain","base_url":%q,"api_key":"k2","supports_reasoning":false}]}`, llmSrv.URL, llmSrv.URL)
	}))
	defer platformSrv.Close()

	t.Setenv("CODEOPC_BUILTIN_LLM_BASE_URL", "")
	t.Setenv("CODEOPC_BUILTIN_LLM_API_KEY", "")
	t.Setenv("CODEOPC_BUILTIN_REASONING_EFFORT", "")
	t.Setenv("CODEOPC_PLATFORM_URL", platformSrv.URL)
	t.Setenv("CODEOPC_USER_TOKEN", "tok-test")

	backend, err := ResolveBackend("builtin", Config{})
	if err != nil {
		t.Fatalf("ResolveBackend failed: %v", err)
	}

	cases := []struct {
		name          string
		model         string
		thinkingLevel string
		wantSet       bool
		wantEffort    string
	}{
		{name: "reasoning model defaults to low", model: "reasoning-model", thinkingLevel: "", wantSet: true, wantEffort: "low"},
		{name: "reasoning model honors explicit level", model: "reasoning-model", thinkingLevel: "high", wantSet: true, wantEffort: "high"},
		{name: "non-reasoning model omits reasoning_effort", model: "plain-model", thinkingLevel: "", wantSet: false},
	}

	for i, tc := range cases {
		sess, err := backend.Execute(context.Background(), "hi", ExecOptions{
			Cwd:           t.TempDir(),
			MaxTurns:      1,
			Model:         tc.model,
			ThinkingLevel: tc.thinkingLevel,
		})
		if err != nil {
			t.Fatalf("%s: Execute failed: %v", tc.name, err)
		}
		for range sess.Messages {
		}
		res := <-sess.Result
		if res.Status != "completed" {
			t.Fatalf("%s: Status = %q, want completed (error=%q)", tc.name, res.Status, res.Error)
		}
		got, has := capturedPayloads[i]["reasoning_effort"]
		if has != tc.wantSet {
			t.Fatalf("%s: reasoning_effort present = %v, want %v (payload=%v)", tc.name, has, tc.wantSet, capturedPayloads[i])
		}
		if tc.wantSet && got != tc.wantEffort {
			t.Fatalf("%s: reasoning_effort = %v, want %q", tc.name, got, tc.wantEffort)
		}
	}
}

func TestBuiltinBackend_PreservesReasoningContentAcrossToolCallsAndResume(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	type capturedMessage struct {
		Role             string `json:"role"`
		Content          any    `json:"content"`
		ReasoningContent string `json:"reasoning_content"`
		ToolCalls        []any  `json:"tool_calls"`
	}

	var calls [][]capturedMessage
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []capturedMessage `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatalf("decode request body: %v", err)
		}
		calls = append(calls, body.Messages)
		callNum := len(calls)

		w.Header().Set("Content-Type", "text/event-stream")
		switch callNum {
		case 1:
			_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"reasoning_content\":\"think-1 \"}}]}\n\n"))
			_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"reasoning_content\":\"think-2\",\"tool_calls\":[{\"index\":0,\"id\":\"call_1\",\"type\":\"function\",\"function\":{\"name\":\"list_dir\",\"arguments\":\"{}\"}}]}}]}\n\n"))
			_, _ = w.Write([]byte("data: [DONE]\n\n"))
		case 2:
			_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"reasoning_content\":\"final-think\",\"content\":\"done-1\"}}]}\n\n"))
			_, _ = w.Write([]byte("data: [DONE]\n\n"))
		case 3:
			_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"reasoning_content\":\"resume-think\",\"tool_calls\":[{\"index\":0,\"id\":\"call_2\",\"type\":\"function\",\"function\":{\"name\":\"list_dir\",\"arguments\":\"{}\"}}]}}]}\n\n"))
			_, _ = w.Write([]byte("data: [DONE]\n\n"))
		case 4:
			_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"done-2\"}}]}\n\n"))
			_, _ = w.Write([]byte("data: [DONE]\n\n"))
		default:
			t.Fatalf("unexpected call number %d", callNum)
		}
	}))
	defer srv.Close()

	t.Setenv("CODEOPC_BUILTIN_LLM_BASE_URL", srv.URL)
	t.Setenv("CODEOPC_BUILTIN_LLM_API_KEY", "test-key")
	t.Setenv("CODEOPC_BUILTIN_LLM_MODEL", "deepseek-reasoner")

	backend, err := ResolveBackend("builtin", Config{})
	if err != nil {
		t.Fatalf("ResolveBackend failed: %v", err)
	}

	cwd := t.TempDir()
	sess1, err := backend.Execute(context.Background(), "step 1", ExecOptions{
		Cwd:      cwd,
		MaxTurns: 4,
	})
	if err != nil {
		t.Fatalf("Execute 1 failed: %v", err)
	}
	var thinkings1 []string
	for msg := range sess1.Messages {
		if msg.Type == MessageThinking {
			thinkings1 = append(thinkings1, msg.Content)
		}
	}
	res1 := <-sess1.Result
	if res1.Status != "completed" || res1.Output != "done-1" {
		t.Fatalf("Run 1 = (%q, %q, err=%q), want (completed, done-1)", res1.Status, res1.Output, res1.Error)
	}
	if strings.Join(thinkings1, "") != "think-1 think-2final-think" {
		t.Fatalf("thinking events = %q, want %q", strings.Join(thinkings1, ""), "think-1 think-2final-think")
	}

	sess2, err := backend.Execute(context.Background(), "step 2", ExecOptions{
		Cwd:             cwd,
		MaxTurns:        4,
		ResumeSessionID: res1.SessionID,
	})
	if err != nil {
		t.Fatalf("Execute 2 failed: %v", err)
	}
	for range sess2.Messages {
	}
	res2 := <-sess2.Result
	if res2.Status != "completed" || res2.Output != "done-2" {
		t.Fatalf("Run 2 = (%q, %q, err=%q), want (completed, done-2)", res2.Status, res2.Output, res2.Error)
	}

	if len(calls) != 4 {
		t.Fatalf("LLM calls = %d, want 4", len(calls))
	}

	// Call 2: same-turn tool-result continuation must carry prior assistant reasoning_content.
	var assistantCall2 *capturedMessage
	for i := range calls[1] {
		if calls[1][i].Role == "assistant" {
			assistantCall2 = &calls[1][i]
			break
		}
	}
	if assistantCall2 == nil {
		t.Fatalf("call 2 missing assistant message: %+v", calls[1])
	}
	if assistantCall2.ReasoningContent != "think-1 think-2" || len(assistantCall2.ToolCalls) != 1 {
		t.Fatalf("call 2 assistant = %+v, want reasoning_content=%q and 1 tool call", *assistantCall2, "think-1 think-2")
	}

	// Call 3: resumed session must restore reasoning_content on both prior assistant turns.
	var resumedAssistants []capturedMessage
	for _, m := range calls[2] {
		if m.Role == "assistant" {
			resumedAssistants = append(resumedAssistants, m)
		}
	}
	if len(resumedAssistants) != 2 {
		t.Fatalf("call 3 assistant count = %d, want 2 (%+v)", len(resumedAssistants), calls[2])
	}
	if resumedAssistants[0].ReasoningContent != "think-1 think-2" || resumedAssistants[1].ReasoningContent != "final-think" {
		t.Fatalf("call 3 assistant reasoning = [%q, %q], want [%q, %q]",
			resumedAssistants[0].ReasoningContent, resumedAssistants[1].ReasoningContent,
			"think-1 think-2", "final-think")
	}

	// Call 4: tool-result continuation after resume must carry resumed turn's reasoning_content.
	var call4Assistants []capturedMessage
	for _, m := range calls[3] {
		if m.Role == "assistant" {
			call4Assistants = append(call4Assistants, m)
		}
	}
	if len(call4Assistants) != 3 {
		t.Fatalf("call 4 assistant count = %d, want 3", len(call4Assistants))
	}
	if call4Assistants[2].ReasoningContent != "resume-think" || len(call4Assistants[2].ToolCalls) != 1 {
		t.Fatalf("call 4 latest assistant = %+v, want reasoning_content=%q and 1 tool call", call4Assistants[2], "resume-think")
	}
}
