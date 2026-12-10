package agent

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/multica-ai/multica/server/pkg/browser"
	"github.com/multica-ai/multica/server/pkg/platformclient"
)

const (
	builtinHTTPTimeout = 5 * time.Minute
)

// builtinBackend implements Backend using an in-process Pi-style Go agent loop
// over OpenAI-compatible Chat Completions (configured via platform-opc's
// /integration/v1/llm/models or explicit CODEOPC_BUILTIN_LLM_* env vars).
type builtinBackend struct {
	cfg Config
}

type builtinLLMConfig struct {
	BaseURL         string
	APIKey          string
	Model           string
	WeComID         string
	ReasoningEffort string
}

type builtinChatMessage struct {
	Role             string            `json:"role"`
	Content          any               `json:"content,omitempty"`
	ReasoningContent string            `json:"reasoning_content,omitempty"`
	ToolCalls        []builtinToolCall `json:"tool_calls,omitempty"`
	ToolCallID       string            `json:"tool_call_id,omitempty"`
}

type builtinToolCall struct {
	Index    int                     `json:"index,omitempty"`
	ID       string                  `json:"id"`
	Type     string                  `json:"type"`
	Function builtinToolCallFunction `json:"function"`
}

type builtinToolCallFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

func (b *builtinBackend) envValue(key string) string {
	if b.cfg.Env != nil {
		if v := strings.TrimSpace(b.cfg.Env[key]); v != "" {
			return v
		}
	}
	return strings.TrimSpace(os.Getenv(key))
}

func extractWeComIDFromToken(rawToken string) string {
	parts := strings.Split(strings.TrimSpace(rawToken), ".")
	if len(parts) != 3 {
		return ""
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return ""
	}
	var claims map[string]any
	if err := json.Unmarshal(payload, &claims); err != nil {
		return ""
	}
	wecomID, _ := claims["wecom_id"].(string)
	return strings.TrimSpace(wecomID)
}

func (b *builtinBackend) resolveReasoningEffort(requestedThinkingLevel string, supportsReasoning bool) string {
	if effort := strings.TrimSpace(requestedThinkingLevel); effort != "" {
		return effort
	}
	if effort := b.envValue("CODEOPC_BUILTIN_REASONING_EFFORT"); effort != "" {
		return effort
	}
	if supportsReasoning {
		return "low"
	}
	return ""
}

func (b *builtinBackend) resolveLLMConfig(ctx context.Context, requestedModel, requestedThinkingLevel string) (builtinLLMConfig, error) {
	wecomID := extractWeComIDFromToken(b.envValue("CODEOPC_USER_TOKEN"))
	if baseURL, apiKey := b.envValue("CODEOPC_BUILTIN_LLM_BASE_URL"), b.envValue("CODEOPC_BUILTIN_LLM_API_KEY"); baseURL != "" && apiKey != "" {
		model := strings.TrimSpace(requestedModel)
		if model == "" {
			model = b.envValue("CODEOPC_BUILTIN_LLM_MODEL")
		}
		if model == "" {
			model = "gpt-4o"
		}
		return builtinLLMConfig{
			BaseURL:         strings.TrimRight(baseURL, "/"),
			APIKey:          apiKey,
			Model:           model,
			WeComID:         wecomID,
			ReasoningEffort: b.resolveReasoningEffort(requestedThinkingLevel, false),
		}, nil
	}

	platformURL := b.envValue("CODEOPC_PLATFORM_URL")
	if platformURL == "" {
		platformURL = platformclient.DefaultPlatformGatewayURL
	}
	userToken := b.envValue("CODEOPC_USER_TOKEN")
	if userToken == "" {
		return builtinLLMConfig{}, fmt.Errorf("built-in agent requires CODEOPC_USER_TOKEN or CODEOPC_BUILTIN_LLM_BASE_URL/CODEOPC_BUILTIN_LLM_API_KEY")
	}

	client := platformclient.NewClient(platformURL, "", 12*time.Second)
	resp, err := client.ListLLMModels(ctx, userToken)
	if err != nil {
		return builtinLLMConfig{}, fmt.Errorf("fetch platform LLM models: %w", err)
	}
	if len(resp.Models) == 0 {
		return builtinLLMConfig{}, fmt.Errorf("no active LLM models configured on platform")
	}

	chosen := resp.Models[0]
	if req := strings.TrimSpace(requestedModel); req != "" {
		for _, m := range resp.Models {
			if m.ModelName == req || m.ID == req || m.Name == req {
				chosen = m
				break
			}
		}
	} else {
		for _, m := range resp.Models {
			if m.IsDefault {
				chosen = m
				break
			}
		}
	}

	baseURL := strings.TrimRight(strings.TrimSpace(chosen.BaseURL), "/")
	if baseURL == "" {
		baseURL = strings.TrimRight(strings.TrimSpace(resp.DefaultPublicURL), "/") + "/v1"
	}
	if chosen.APIKey == "" {
		return builtinLLMConfig{}, fmt.Errorf("selected LLM model %q has empty api_key", chosen.ModelName)
	}
	return builtinLLMConfig{
		BaseURL:         baseURL,
		APIKey:          chosen.APIKey,
		Model:           chosen.ModelName,
		WeComID:         wecomID,
		ReasoningEffort: b.resolveReasoningEffort(requestedThinkingLevel, chosen.SupportsReasoning),
	}, nil
}

func randomBuiltinSessionID() string {
	var raw [8]byte
	_, _ = rand.Read(raw[:])
	return "builtin-" + hex.EncodeToString(raw[:])
}

func builtinSessionFilePath(sessionID string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "", fmt.Errorf("resolve home dir: %w", err)
	}
	safe := filepath.Base(strings.TrimSpace(sessionID))
	if safe == "" || safe == "." || safe == ".." {
		return "", fmt.Errorf("invalid session id")
	}
	return filepath.Join(home, ".codeopc", "builtin-sessions", safe+".jsonl"), nil
}

func loadBuiltinSession(sessionID string) []builtinChatMessage {
	path, err := builtinSessionFilePath(sessionID)
	if err != nil {
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var out []builtinChatMessage
	scanner := bufio.NewScanner(bytes.NewReader(data))
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var msg builtinChatMessage
		if json.Unmarshal([]byte(line), &msg) == nil && msg.Role != "" {
			out = append(out, msg)
		}
	}
	return out
}

func saveBuiltinSession(sessionID string, messages []builtinChatMessage) {
	path, err := builtinSessionFilePath(sessionID)
	if err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return
	}
	var b bytes.Buffer
	for _, msg := range messages {
		if msg.Role == "system" {
			continue
		}
		line, err := json.Marshal(msg)
		if err != nil {
			continue
		}
		b.Write(line)
		b.WriteByte('\n')
	}
	_ = os.WriteFile(path, b.Bytes(), 0o600)
}

func buildBuiltinSystemPrompt(opts ExecOptions) string {
	var parts []string
	parts = append(parts, "You are the user's personal CodeOPC companion agent running natively inside their desktop client. Be concise, accurate, and action-oriented. Use the provided workspace tools to inspect files, edit code, and run commands when needed, and use `read_image` for images/attachments or the `codeopc` CLI on `PATH` (or built-in platform tools) for workspace, project, and issue operations.")
	if opts.BrowserEnabled {
		parts = append(parts, "You also have `use_browser` enabled to automate web pages in a visible browser window (`open`, `snapshot`, `click`, `type`, `select`, `scroll`, `wait`, `eval`, `screenshot`, `close`). Keep the browser window open after finishing your response so the user can continue with follow-up actions; only call `action=\"close\"` when the user explicitly asks to close the browser.")
	}
	if strings.TrimSpace(opts.SystemPrompt) != "" {
		parts = append(parts, strings.TrimSpace(opts.SystemPrompt))
	}
	if opts.Cwd != "" {
		for _, name := range []string{"AGENTS.md", "CLAUDE.md"} {
			if raw, err := os.ReadFile(filepath.Join(opts.Cwd, name)); err == nil && len(raw) > 0 {
				content := string(raw)
				if len(content) > 16*1024 {
					content = content[:16*1024]
				}
				parts = append(parts, fmt.Sprintf("## Workspace Context (%s)\n%s", name, content))
				break
			}
		}
	}
	return strings.Join(parts, "\n\n")
}

func (b *builtinBackend) Execute(ctx context.Context, prompt string, opts ExecOptions) (*Session, error) {
	runCtx, cancel := runContext(ctx, opts.Timeout)
	messagesCh := make(chan Message, 64)
	resultCh := make(chan Result, 1)
	steerCh := make(chan string, 16)

	var stateMu sync.Mutex
	active := true

	sess := &Session{
		Messages: messagesCh,
		Result:   resultCh,
		SupplementReady: func() bool {
			stateMu.Lock()
			defer stateMu.Unlock()
			return active
		},
		Supplement: func(sCtx context.Context, text string) error {
			stateMu.Lock()
			isActive := active
			stateMu.Unlock()
			if !isActive {
				return ErrSupplementTurnEnded
			}
			select {
			case steerCh <- text:
				return nil
			case <-sCtx.Done():
				return sCtx.Err()
			}
		},
	}

	go func() {
		defer cancel()
		defer func() {
			stateMu.Lock()
			active = false
			stateMu.Unlock()
			close(messagesCh)
		}()

		start := time.Now()
		sessionID := strings.TrimSpace(opts.ResumeSessionID)
		if sessionID == "" {
			sessionID = randomBuiltinSessionID()
		}

		messagesCh <- Message{
			Type:      MessageStatus,
			Status:    "session_started",
			SessionID: sessionID,
		}

		llmCfg, err := b.resolveLLMConfig(runCtx, opts.Model, opts.ThinkingLevel)
		if err != nil {
			messagesCh <- Message{Type: MessageError, Content: err.Error()}
			resultCh <- Result{
				Status:     "failed",
				Error:      err.Error(),
				DurationMs: time.Since(start).Milliseconds(),
				SessionID:  sessionID,
			}
			close(resultCh)
			return
		}

		history := make([]builtinChatMessage, 0, 16)
		if sys := buildBuiltinSystemPrompt(opts); sys != "" {
			history = append(history, builtinChatMessage{Role: "system", Content: sys})
		}
		if opts.ResumeSessionID != "" {
			history = append(history, loadBuiltinSession(sessionID)...)
		}
		history = append(history, builtinChatMessage{Role: "user", Content: prompt})

		maxTurns := opts.MaxTurns

		tools := builtinToolDefinitions(opts.BrowserEnabled)
		var browserMgr *browser.Manager
		if opts.BrowserEnabled {
			browserMgr = browser.DefaultPool.Get(opts.BrowserSessionKey)
		}
		mcpRegistry := startBuiltinMCPRegistry(runCtx, opts.McpConfig, opts.Cwd, tools)
		defer mcpRegistry.Close()
		tools = append(tools, mcpRegistry.defs...)
		usageTotal := TokenUsage{}
		var finalOutput string
		deniedTools := make(map[string]bool)
		consecutiveToolFailures := make(map[string]int)
		consecutiveErrorTurns := 0

		for turn := 0; maxTurns <= 0 || turn < maxTurns; turn++ {
			// Drain any pending steering instructions before the next model turn.
		drainSteer:
			for {
				select {
				case extra := <-steerCh:
					if strings.TrimSpace(extra) != "" {
						history = append(history, builtinChatMessage{Role: "user", Content: extra})
					}
				default:
					break drainSteer
				}
			}

			assistantMsg, turnUsage, callErr := streamBuiltinChatCompletion(runCtx, llmCfg, history, tools, messagesCh)
			if callErr != nil {
				status := "failed"
				if runCtx.Err() != nil {
					status = "cancelled"
				}
				messagesCh <- Message{Type: MessageError, Content: callErr.Error()}
				saveBuiltinSession(sessionID, history)
				resultCh <- Result{
					Status:     status,
					Output:     finalOutput,
					Error:      callErr.Error(),
					DurationMs: time.Since(start).Milliseconds(),
					SessionID:  sessionID,
					Usage:      map[string]TokenUsage{llmCfg.Model: usageTotal},
				}
				close(resultCh)
				return
			}

			usageTotal.InputTokens += turnUsage.InputTokens
			usageTotal.OutputTokens += turnUsage.OutputTokens
			usageTotal.CacheReadTokens += turnUsage.CacheReadTokens
			if opts.OnUsage != nil && (usageTotal.InputTokens > 0 || usageTotal.OutputTokens > 0) {
				opts.OnUsage(map[string]TokenUsage{llmCfg.Model: usageTotal})
			}

			history = append(history, assistantMsg)
			if text, ok := assistantMsg.Content.(string); ok && strings.TrimSpace(text) != "" {
				finalOutput = text
			}

			if len(assistantMsg.ToolCalls) == 0 {
				saveBuiltinSession(sessionID, history)
				resultCh <- Result{
					Status:     "completed",
					Output:     finalOutput,
					DurationMs: time.Since(start).Milliseconds(),
					SessionID:  sessionID,
					Usage:      map[string]TokenUsage{llmCfg.Model: usageTotal},
				}
				close(resultCh)
				return
			}

			var pendingImageParts []map[string]any
			turnHadSuccess := false
			for _, tc := range assistantMsg.ToolCalls {
				var parsedArgs map[string]any
				if strings.TrimSpace(tc.Function.Arguments) != "" {
					_ = json.Unmarshal([]byte(tc.Function.Arguments), &parsedArgs)
				}
				messagesCh <- Message{
					Type:   MessageToolUse,
					Tool:   tc.Function.Name,
					CallID: tc.ID,
					Input:  parsedArgs,
				}
				var output string
				if tc.Function.Name == "read_image" {
					dataURI, resolved, byteLen, imgErr := readBuiltinImageDataURI(runCtx, opts, parsedArgs)
					if imgErr != nil {
						output = "error: " + imgErr.Error()
					} else {
						output = fmt.Sprintf("image loaded for visual inspection: %s (%d bytes)", resolved, byteLen)
						pendingImageParts = append(pendingImageParts, map[string]any{
							"type": "image_url",
							"image_url": map[string]any{
								"url": dataURI,
							},
						})
					}
				} else if tc.Function.Name == "use_browser" {
					if browserMgr == nil {
						output = "error: use_browser is disabled for this agent"
					} else if out, bErr := browserMgr.UseBrowser(runCtx, opts.Cwd, parsedArgs); bErr != nil {
						output = "error: " + bErr.Error()
					} else {
						output = out
					}
				} else if deniedTools[tc.Function.Name] {
					output = "error: permission denied by host user — this tool was already rejected by the host user for this task. Do not retry; inform the user directly."
				} else if consecutiveToolFailures[tc.Function.Name] >= 2 {
					output = fmt.Sprintf("error: tool %q failed repeatedly in this turn; do not retry it and inform the user directly.", tc.Function.Name)
				} else if mcpRegistry.HasTool(tc.Function.Name) {
					output = mcpRegistry.CallTool(runCtx, tc.Function.Name, parsedArgs)
				} else {
					output = executeBuiltinTool(runCtx, opts, tc.Function.Name, parsedArgs)
					if strings.HasPrefix(output, "error: permission denied by host user") {
						deniedTools[tc.Function.Name] = true
					}
				}
				if strings.HasPrefix(strings.TrimSpace(output), "error:") {
					consecutiveToolFailures[tc.Function.Name]++
				} else {
					consecutiveToolFailures[tc.Function.Name] = 0
					turnHadSuccess = true
				}
				messagesCh <- Message{
					Type:   MessageToolResult,
					Tool:   tc.Function.Name,
					CallID: tc.ID,
					Output: output,
				}
				history = append(history, builtinChatMessage{
					Role:       "tool",
					ToolCallID: tc.ID,
					Content:    output,
				})
			}
			if len(pendingImageParts) > 0 {
				contentParts := make([]map[string]any, 0, len(pendingImageParts)+1)
				contentParts = append(contentParts, map[string]any{
					"type": "text",
					"text": "Attached image(s) from read_image for visual inspection:",
				})
				contentParts = append(contentParts, pendingImageParts...)
				history = append(history, builtinChatMessage{
					Role:    "user",
					Content: contentParts,
				})
			}
			if !turnHadSuccess {
				consecutiveErrorTurns++
				if consecutiveErrorTurns >= 3 {
					break
				}
			} else {
				consecutiveErrorTurns = 0
			}
		}

		// Graceful wrap-up: instead of failing abruptly with partial tool
		// results discarded, ask the model for one final summary without tools.
		wrapUpHistory := append(append([]builtinChatMessage(nil), history...), builtinChatMessage{
			Role:    "user",
			Content: "You have reached the tool-call turn limit. Do not call any more tools. Summarize your findings, completed work, and any remaining gaps clearly for the user.",
		})
		if wrapMsg, wrapUsage, wrapErr := streamBuiltinChatCompletion(runCtx, llmCfg, wrapUpHistory, nil, messagesCh); wrapErr == nil {
			usageTotal.InputTokens += wrapUsage.InputTokens
			usageTotal.OutputTokens += wrapUsage.OutputTokens
			usageTotal.CacheReadTokens += wrapUsage.CacheReadTokens
			if opts.OnUsage != nil && (usageTotal.InputTokens > 0 || usageTotal.OutputTokens > 0) {
				opts.OnUsage(map[string]TokenUsage{llmCfg.Model: usageTotal})
			}
			history = append(wrapUpHistory, wrapMsg)
			if text, ok := wrapMsg.Content.(string); ok && strings.TrimSpace(text) != "" {
				finalOutput = text
				saveBuiltinSession(sessionID, history)
				resultCh <- Result{
					Status:     "completed",
					Output:     finalOutput,
					DurationMs: time.Since(start).Milliseconds(),
					SessionID:  sessionID,
					Usage:      map[string]TokenUsage{llmCfg.Model: usageTotal},
				}
				close(resultCh)
				return
			}
		}

		saveBuiltinSession(sessionID, history)
		errMsg := fmt.Sprintf("reached maximum turns (%d)", maxTurns)
		resultCh <- Result{
			Status:     "failed",
			Output:     finalOutput,
			Error:      errMsg,
			DurationMs: time.Since(start).Milliseconds(),
			SessionID:  sessionID,
			Usage:      map[string]TokenUsage{llmCfg.Model: usageTotal},
		}
		close(resultCh)
	}()

	return sess, nil
}

func streamBuiltinChatCompletion(
	ctx context.Context,
	cfg builtinLLMConfig,
	messages []builtinChatMessage,
	tools []builtinToolDef,
	outCh chan<- Message,
) (builtinChatMessage, TokenUsage, error) {
	metadata := map[string]any{
		"team_id": "codeopc",
	}
	payload := map[string]any{
		"model":          cfg.Model,
		"messages":       messages,
		"tools":          tools,
		"stream":         true,
		"stream_options": map[string]any{"include_usage": true},
	}
	if cfg.WeComID != "" {
		payload["user"] = cfg.WeComID
		metadata["user_id"] = cfg.WeComID
	}
	if cfg.ReasoningEffort != "" {
		payload["reasoning_effort"] = cfg.ReasoningEffort
	}
	payload["metadata"] = metadata
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return builtinChatMessage{}, TokenUsage{}, err
	}

	endpoint := strings.TrimRight(cfg.BaseURL, "/") + "/chat/completions"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return builtinChatMessage{}, TokenUsage{}, err
	}
	req.Header.Set("Authorization", "Bearer "+cfg.APIKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("x-from", "codeopc")
	req.Header.Set("x-team-id", "codeopc")
	req.Header.Set("x-litellm-customer-team-id", "codeopc")
	if cfg.WeComID != "" {
		req.Header.Set("x-user-id", cfg.WeComID)
		req.Header.Set("x-litellm-customer-member-id", cfg.WeComID)
	}

	httpClient := &http.Client{Timeout: builtinHTTPTimeout}
	resp, err := httpClient.Do(req)
	if err != nil {
		return builtinChatMessage{}, TokenUsage{}, err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 8192))
		return builtinChatMessage{}, TokenUsage{}, fmt.Errorf("LLM API returned %d: %s", resp.StatusCode, strings.TrimSpace(string(errBody)))
	}

	var textBuf strings.Builder
	var reasoningBuf strings.Builder
	toolMap := make(map[int]*builtinToolCall)
	var toolOrder []int
	usage := TokenUsage{}

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "[DONE]" {
			break
		}
		var chunk struct {
			Choices []struct {
				Delta struct {
					Content          string            `json:"content"`
					ReasoningContent string            `json:"reasoning_content"`
					ToolCalls        []builtinToolCall `json:"tool_calls"`
				} `json:"delta"`
			} `json:"choices"`
			Usage *struct {
				PromptTokens        int64 `json:"prompt_tokens"`
				CompletionTokens    int64 `json:"completion_tokens"`
				PromptTokensDetails *struct {
					CachedTokens int64 `json:"cached_tokens"`
				} `json:"prompt_tokens_details"`
			} `json:"usage"`
		}
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			continue
		}
		if chunk.Usage != nil {
			usage.InputTokens = chunk.Usage.PromptTokens
			usage.OutputTokens = chunk.Usage.CompletionTokens
			if chunk.Usage.PromptTokensDetails != nil {
				usage.CacheReadTokens = chunk.Usage.PromptTokensDetails.CachedTokens
				if usage.InputTokens >= usage.CacheReadTokens {
					usage.InputTokens -= usage.CacheReadTokens
				}
			}
		}
		for _, ch := range chunk.Choices {
			if ch.Delta.ReasoningContent != "" {
				reasoningBuf.WriteString(ch.Delta.ReasoningContent)
				outCh <- Message{Type: MessageThinking, Content: ch.Delta.ReasoningContent}
			}
			if ch.Delta.Content != "" {
				textBuf.WriteString(ch.Delta.Content)
				outCh <- Message{Type: MessageText, Content: ch.Delta.Content}
			}
			for _, tc := range ch.Delta.ToolCalls {
				existing, ok := toolMap[tc.Index]
				if !ok {
					existing = &builtinToolCall{
						Index: tc.Index,
						ID:    tc.ID,
						Type:  tc.Type,
					}
					if existing.Type == "" {
						existing.Type = "function"
					}
					toolMap[tc.Index] = existing
					toolOrder = append(toolOrder, tc.Index)
				}
				if tc.ID != "" {
					existing.ID = tc.ID
				}
				if tc.Function.Name != "" {
					existing.Function.Name += tc.Function.Name
				}
				if tc.Function.Arguments != "" {
					existing.Function.Arguments += tc.Function.Arguments
				}
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return builtinChatMessage{}, usage, err
	}

	var toolCalls []builtinToolCall
	for _, idx := range toolOrder {
		tc := toolMap[idx]
		if tc.ID == "" {
			tc.ID = fmt.Sprintf("call_%d", idx)
		}
		toolCalls = append(toolCalls, *tc)
	}

	msg := builtinChatMessage{
		Role:      "assistant",
		ToolCalls: toolCalls,
	}
	if reasoningBuf.Len() > 0 {
		msg.ReasoningContent = reasoningBuf.String()
	}
	if textBuf.Len() > 0 {
		msg.Content = textBuf.String()
	}
	return msg, usage, nil
}

// DiscoverBuiltinModels queries platform-opc's /integration/v1/llm/models for
// the built-in personal agent runtime. When userToken is empty, it returns an
// empty catalog so callers can degrade to manual model entry without error.
func DiscoverBuiltinModels(ctx context.Context, platformURL, userToken string) (Catalog, error) {
	token := strings.TrimSpace(userToken)
	if token == "" {
		return Catalog{Models: []Model{}}, nil
	}
	baseURL := strings.TrimSpace(platformURL)
	if baseURL == "" {
		baseURL = platformclient.DefaultPlatformGatewayURL
	}
	client := platformclient.NewClient(baseURL, "", 12*time.Second)
	resp, err := client.ListLLMModels(ctx, token)
	if err != nil {
		return Catalog{Models: []Model{}, Fallback: true}, err
	}
	models := make([]Model, 0, len(resp.Models))
	for _, m := range resp.Models {
		id := strings.TrimSpace(m.ModelName)
		if id == "" {
			id = strings.TrimSpace(m.ID)
		}
		if id == "" {
			continue
		}
		label := strings.TrimSpace(m.Name)
		if label == "" {
			label = id
		}
		var thinking *ModelThinking
		if m.SupportsReasoning {
			thinking = &ModelThinking{
				SupportedLevels: []ThinkingLevel{
					{Value: "low", Label: "Low"},
					{Value: "medium", Label: "Medium"},
					{Value: "high", Label: "High"},
					{Value: "max", Label: "Max"},
				},
				DefaultLevel: "low",
			}
		}
		models = append(models, Model{
			ID:       id,
			Label:    label,
			Provider: strings.TrimSpace(resp.ProviderName),
			Default:  m.IsDefault,
			Thinking: thinking,
		})
	}
	return Catalog{Models: models}, nil
}
