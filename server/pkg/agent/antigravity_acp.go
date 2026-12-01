package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
)

const antigravityACPReaderDrainGrace = 2 * time.Second

// antigravityACPBlockedArgs are flags hardcoded by the daemon in ACP mode
// that must not be overridden by user-configured custom_args.
var antigravityACPBlockedArgs = map[string]blockedArgMode{
	"acp":                            blockedStandalone,
	"--stdio":                        blockedStandalone,
	"--dangerously-skip-permissions": blockedStandalone,
	"--add-dir":                      blockedWithValue,
	"--worker":                       blockedStandalone,
	"--login":                        blockedStandalone,
	"-p":                             blockedWithValue,
	"--print":                        blockedWithValue,
	"--prompt":                       blockedWithValue,
	"-i":                             blockedStandalone,
	"--prompt-interactive":           blockedStandalone,
	"--output-format":                blockedWithValue,
}

func (b *antigravityBackend) executeACP(ctx context.Context, execPath, prompt string, opts ExecOptions) (*Session, error) {
	logger := b.cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	mcpServers, err := buildACPMcpServers(opts.McpConfig, logger)
	if err != nil {
		return nil, fmt.Errorf("antigravity: invalid mcp_config: %w", err)
	}

	timeout := opts.Timeout
	runCtx, cancel := runContext(ctx, timeout)

	if opts.SkillInvocation != nil {
		prompt = opts.SkillInvocation.antigravityPrompt(false)
	}

	agyArgs := []string{"acp"}
	if !opts.RequireApproval {
		agyArgs = append(agyArgs, "--dangerously-skip-permissions")
	}
	if opts.Cwd != "" {
		agyArgs = append(agyArgs, "--add-dir", filepath.Clean(opts.Cwd))
	}
	agyArgs = append(agyArgs, filterCustomArgs(opts.ExtraArgs, antigravityACPBlockedArgs, logger)...)
	agyArgs = append(agyArgs, filterCustomArgs(opts.CustomArgs, antigravityACPBlockedArgs, logger)...)

	cmd := b.cfg.commandAt(execPath).exec(runCtx, agyArgs...)
	hideAgentWindow(cmd)
	b.cfg.logAgentCommand(cmd, newAgentCommandLogArgs(agyArgs, trustAgentCommandPositional(0, "acp")))
	if opts.Cwd != "" {
		cmd.Dir = opts.Cwd
	}
	cmd.Env = buildEnv(b.cfg.Env)

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		return nil, fmt.Errorf("antigravity acp stdout pipe: %w", err)
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return nil, fmt.Errorf("antigravity acp stdin pipe: %w", err)
	}

	providerErr := newACPProviderErrorSniffer("antigravity")
	stderr, err := cmd.StderrPipe()
	if err != nil {
		cancel()
		return nil, fmt.Errorf("antigravity acp stderr pipe: %w", err)
	}

	if err := startOwnedProcessTree(cmd, logger); err != nil {
		cancel()
		return nil, fmt.Errorf("start antigravity acp: %w", err)
	}

	stderrSink := io.MultiWriter(newLogWriter(logger, "[antigravity:stderr] "), providerErr)
	stderrDone := make(chan struct{})
	go func() {
		defer close(stderrDone)
		_, _ = io.Copy(stderrSink, stderr)
	}()

	logger.Info("antigravity acp started", "pid", cmd.Process.Pid, "cwd", opts.Cwd)

	msgCh := make(chan Message, 256)
	resCh := make(chan Result, 1)

	var deliverable acpDeliverableTracker
	var streamingCurrentTurn atomic.Bool
	promptDone := make(chan hermesPromptResult, 1)
	activity := make(chan struct{}, 1)

	c := &hermesClient{
		cfg:                   b.cfg,
		stdin:                 stdin,
		pending:               make(map[int]*pendingRPC),
		pendingTools:          make(map[string]*pendingToolCall),
		requireApproval:       opts.RequireApproval,
		approvalTaskID:        opts.ApprovalTaskID,
		approvalAgentName:     opts.ApprovalAgentName,
		approvalInitiatorID:   opts.ApprovalInitiatorID,
		approvalInitiatorName: opts.ApprovalInitiatorName,
		acceptNotification: func(string) bool {
			return streamingCurrentTurn.Load()
		},
		onActivity: func() {
			select {
			case activity <- struct{}{}:
			default:
			}
		},
		onMessage: func(msg Message) {
			if !streamingCurrentTurn.Load() {
				return
			}
			deliverable.observe(msg)
			trySend(msgCh, msg)
		},
		onPromptDone: func(result hermesPromptResult) {
			if !streamingCurrentTurn.Load() {
				return
			}
			select {
			case promptDone <- result:
			default:
			}
		},
	}

	readerDone := make(chan struct{})
	go func() {
		defer close(readerDone)
		scanner := newAgentStreamScanner(stdout)
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == "" {
				continue
			}
			c.handleLine(line)
		}
		if scanErr := scanner.Err(); scanErr != nil {
			_ = stdout.Close()
			c.closeAllPending(fmt.Errorf("antigravity stdout scan failed: %w", scanErr))
		} else {
			c.closeAllPending(fmt.Errorf("antigravity process exited"))
		}
	}()

	go func() {
		defer cancel()
		defer close(msgCh)
		defer close(resCh)
		defer func() {
			stdin.Close()
			_ = cmd.Wait()
			releaseProcessGroup(cmd)
		}()

		startTime := time.Now()
		finalStatus := "completed"
		var finalError string
		var sessionID string
		var resumeRejected bool

		initResult, err := c.request(runCtx, "initialize", map[string]any{
			"protocolVersion": 1,
			"clientInfo": map[string]any{
				"name":    "multica-agent-sdk",
				"version": "0.2.0",
			},
			"clientCapabilities": map[string]any{},
		})
		if err != nil {
			finalStatus, finalError = antigravityACPRequestFailure(runCtx, timeout, fmt.Sprintf("antigravity initialize failed: %v", err))
			resCh <- Result{Status: finalStatus, Error: finalError, DurationMs: time.Since(startTime).Milliseconds()}
			return
		}

		mcpServers = filterACPMcpServersByCapability(mcpServers, extractACPMcpCapabilities(initResult), "antigravity", b.cfg)

		cwd := opts.Cwd
		if cwd == "" {
			cwd = "."
		}

		var sessionResult json.RawMessage
		if opts.ResumeSessionID != "" {
			loadParams := map[string]any{
				"cwd":        cwd,
				"sessionId":  opts.ResumeSessionID,
				"mcpServers": mcpServers,
			}
			sessionResult, err = c.request(runCtx, "session/load", loadParams)
			if err != nil {
				finalStatus, finalError = antigravityACPRequestFailure(runCtx, timeout, fmt.Sprintf("antigravity session/load failed: %v", err))
				if finalStatus == "failed" && isACPSessionNotFound(err) {
					sessionID = ""
					resumeRejected = true
				}
				resCh <- Result{Status: finalStatus, Error: finalError, DurationMs: time.Since(startTime).Milliseconds(), ResumeRejected: resumeRejected}
				return
			}
			var changed bool
			sessionID, changed = resolveResumedSessionID(opts.ResumeSessionID, sessionResult)
			if changed {
				logger.Warn("agent returned a different session id on resume; continuing with the new id",
					"backend", "antigravity",
					"requested", opts.ResumeSessionID,
					"actual", sessionID,
				)
			}
		} else {
			newParams := map[string]any{
				"cwd":        cwd,
				"mcpServers": mcpServers,
			}
			sessionResult, err = c.request(runCtx, "session/new", newParams)
			if err != nil {
				finalStatus, finalError = antigravityACPRequestFailure(runCtx, timeout, fmt.Sprintf("antigravity session/new failed: %v", err))
				resCh <- Result{Status: finalStatus, Error: finalError, DurationMs: time.Since(startTime).Milliseconds()}
				return
			}
			sessionID = extractACPSessionID(sessionResult)
			if sessionID == "" {
				finalStatus = "failed"
				finalError = "antigravity session/new returned no session ID"
				resCh <- Result{Status: finalStatus, Error: finalError, DurationMs: time.Since(startTime).Milliseconds()}
				return
			}
		}

		if sessionID == "" {
			finalStatus = "failed"
			finalError = "antigravity session ID is empty"
			resCh <- Result{Status: finalStatus, Error: finalError, DurationMs: time.Since(startTime).Milliseconds(), ResumeRejected: resumeRejected}
			return
		}

		c.sessionID = sessionID
		logger.Info("antigravity acp session ready", "session_id", sessionID)

		if opts.Model != "" {
			if _, err := c.request(runCtx, "session/set_model", map[string]any{
				"sessionId": sessionID,
				"modelId":   opts.Model,
			}); err != nil {
				logger.Warn("antigravity session/set_model failed", "error", err, "requested_model", opts.Model)
				finalStatus, finalError = antigravityACPRequestFailure(runCtx, timeout, fmt.Sprintf("antigravity could not switch to model %q: %v", opts.Model, err))
				if setupFailureWithholdsSessionID(opts) {
					sessionID = ""
				} else if finalStatus == "failed" && isACPSessionNotFound(err) {
					sessionID = ""
					resumeRejected = true
				}
				resCh <- Result{
					Status:         finalStatus,
					Error:          finalError,
					DurationMs:     time.Since(startTime).Milliseconds(),
					SessionID:      sessionID,
					ResumeRejected: resumeRejected,
				}
				return
			}
		}

		applyACPEffortOption(runCtx, c.request, "antigravity", logger,
			sessionID, sessionResult, opts.ThinkingLevel, opts.Model == "")

		userText := prompt
		if opts.SystemPrompt != "" {
			userText = opts.SystemPrompt + "\n\n---\n\n" + prompt
		}

		streamingCurrentTurn.Store(true)
		_, err = c.request(runCtx, "session/prompt", map[string]any{
			"sessionId": sessionID,
			"prompt": []map[string]any{
				{"type": "text", "text": userText},
			},
		})
		if err != nil {
			finalStatus, finalError = antigravityACPRequestFailure(runCtx, timeout, fmt.Sprintf("antigravity session/prompt failed: %v", err))
			if finalStatus == "failed" && opts.ResumeSessionID != "" && isACPSessionNotFound(err) {
				sessionID = ""
				resumeRejected = true
			}
		} else {
			select {
			case pr := <-promptDone:
				switch pr.stopReason {
				case "end_turn":
				case "cancelled":
					finalStatus = "aborted"
					finalError = "antigravity cancelled the prompt"
				case "error":
					finalStatus = "failed"
					finalError = "antigravity ended the prompt with stopReason=error"
				default:
					finalStatus = "failed"
					finalError = fmt.Sprintf("antigravity returned unsupported stopReason %q", pr.stopReason)
				}
				c.mergeUsage(pr.usage)
			default:
				finalStatus = "failed"
				finalError = "antigravity returned no prompt completion result"
			}
			waitForACPNotificationQuiescence(runCtx, activity, readerDone, acpNotificationQuietTime, antigravityACPReaderDrainGrace)
		}

		duration := time.Since(startTime)
		logger.Info("antigravity acp finished", "pid", cmd.Process.Pid, "status", finalStatus, "duration", duration.Round(time.Millisecond).String())

		stdin.Close()
		cancel()

		<-readerDone
		<-stderrDone
		streamingCurrentTurn.Store(false)

		finalOutput, providerErrorOutput := deliverable.result()
		finalStatus, finalError = promoteACPResultOnProviderError(finalStatus, finalError, providerErrorOutput, providerErr)

		u := c.accumulatedUsage()
		var usageMap map[string]TokenUsage
		if acpTokenUsagePresent(u) || u.CostUSDTicks > 0 {
			model := opts.Model
			if model == "" {
				model = "unknown"
			}
			usageMap = map[string]TokenUsage{model: u}
		}

		resCh <- Result{
			Status:         finalStatus,
			Output:         finalOutput,
			Error:          finalError,
			DurationMs:     duration.Milliseconds(),
			SessionID:      sessionID,
			ResumeRejected: resumeRejected,
			Usage:          usageMap,
		}
	}()

	return &Session{Messages: msgCh, Result: resCh}, nil
}

func antigravityACPRequestFailure(ctx context.Context, timeout time.Duration, fallback string) (string, string) {
	if ctx.Err() == context.DeadlineExceeded {
		return "timeout", fmt.Sprintf("antigravity timed out after %s", timeout)
	}
	if ctx.Err() == context.Canceled {
		return "aborted", fallback
	}
	return "failed", fallback
}
