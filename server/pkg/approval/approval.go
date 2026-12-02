package approval

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

const DefaultTimeout = 60 * time.Second

var ErrNoPrompter = errors.New("no desktop approval prompter is attached")

// Request describes a potentially dangerous tool action triggered by a guest user
// that requires explicit approval from the host machine's user.
type Request struct {
	ID            string `json:"id"`
	TaskID        string `json:"task_id,omitempty"`
	AgentName     string `json:"agent_name,omitempty"`
	InitiatorID   string `json:"initiator_id,omitempty"`
	InitiatorName string `json:"initiator_name,omitempty"`
	Tool          string `json:"tool"`
	Summary       string `json:"summary"`
	Detail        string `json:"detail,omitempty"`
	TimeoutSec    int    `json:"timeout_sec"`
}

// Decision is the host user's response to an approval Request.
type Decision struct {
	Allowed         bool   `json:"allowed"`
	RememberForTask bool   `json:"remember_for_task,omitempty"`
	Reason          string `json:"reason,omitempty"`
}

// Prompter presents an approval Request to the local user and blocks until
// the user responds or ctx expires.
type Prompter interface {
	PromptApproval(ctx context.Context, req Request) (Decision, error)
}

// PrompterFunc adapts a function to Prompter.
type PrompterFunc func(ctx context.Context, req Request) (Decision, error)

func (f PrompterFunc) PromptApproval(ctx context.Context, req Request) (Decision, error) {
	return f(ctx, req)
}

// Broker coordinates local approval requests, per-task remembered grants, and
// response delivery from the desktop UI.
type Broker struct {
	mu       sync.Mutex
	prompter Prompter
	pending  map[string]chan Decision
	// remembered stores "<taskID>\x00<tool>" -> true when the user chose
	// "remember for this task".
	remembered map[string]bool
}

// NewBroker constructs an empty Broker.
func NewBroker() *Broker {
	return &Broker{
		pending:    make(map[string]chan Decision),
		remembered: make(map[string]bool),
	}
}

// DefaultBroker is the process-wide broker shared by the embedded daemon,
// agent backends, and the Wails desktop UI.
var DefaultBroker = NewBroker()

// SetPrompter registers (or clears with nil) the UI prompter.
func (b *Broker) SetPrompter(p Prompter) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.prompter = p
}

// HasPrompter reports whether a UI prompter is currently registered.
func (b *Broker) HasPrompter() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.prompter != nil
}

// RegisterPending creates a waiter channel for a request ID so Respond can
// deliver the user's decision.
func (b *Broker) RegisterPending(id string) <-chan Decision {
	ch := make(chan Decision, 1)
	b.mu.Lock()
	b.pending[id] = ch
	b.mu.Unlock()
	return ch
}

// UnregisterPending removes a pending waiter without delivering a decision.
func (b *Broker) UnregisterPending(id string) {
	b.mu.Lock()
	delete(b.pending, id)
	b.mu.Unlock()
}

// Respond delivers the user's decision for a pending request ID. Returns false
// if the request ID is no longer pending.
func (b *Broker) Respond(id string, d Decision) bool {
	b.mu.Lock()
	ch, ok := b.pending[id]
	if ok {
		delete(b.pending, id)
	}
	b.mu.Unlock()
	if !ok {
		return false
	}
	select {
	case ch <- d:
	default:
	}
	return true
}

// ClearTask removes any remembered per-task grants once a task finishes.
func (b *Broker) ClearTask(taskID string) {
	if taskID == "" {
		return
	}
	prefix := taskID + "\x00"
	b.mu.Lock()
	for k := range b.remembered {
		if strings.HasPrefix(k, prefix) {
			delete(b.remembered, k)
		}
	}
	b.mu.Unlock()
}

// Request asks the host user for permission to run a dangerous tool. If the
// user previously allowed the same tool for this task, it returns Allowed=true
// immediately. If no prompter is attached, it fails closed.
func (b *Broker) Request(ctx context.Context, req Request) (Decision, error) {
	toolKey := normalizeToolName(req.Tool)
	if req.TaskID != "" && toolKey != "" {
		b.mu.Lock()
		ok := b.remembered[req.TaskID+"\x00"+toolKey]
		b.mu.Unlock()
		if ok {
			return Decision{Allowed: true, Reason: "remembered for task"}, nil
		}
	}

	b.mu.Lock()
	p := b.prompter
	b.mu.Unlock()
	if p == nil {
		return Decision{Allowed: false, Reason: ErrNoPrompter.Error()}, ErrNoPrompter
	}

	if req.ID == "" {
		req.ID = newRequestID()
	}
	if req.TimeoutSec <= 0 {
		req.TimeoutSec = int(DefaultTimeout.Seconds())
	}

	promptCtx, cancel := context.WithTimeout(ctx, time.Duration(req.TimeoutSec)*time.Second)
	defer cancel()

	dec, err := p.PromptApproval(promptCtx, req)
	if err != nil {
		return Decision{Allowed: false, Reason: err.Error()}, err
	}
	if dec.Allowed && dec.RememberForTask && req.TaskID != "" && toolKey != "" {
		b.mu.Lock()
		b.remembered[req.TaskID+"\x00"+toolKey] = true
		b.mu.Unlock()
	}
	return dec, nil
}

// IsDangerousTool reports whether toolName (with optional raw args) can mutate
// local state, run commands, or drive the local browser, and therefore requires
// host user approval when triggered by a guest user.
func IsDangerousTool(toolName string, args map[string]any) bool {
	switch normalizeToolName(toolName) {
	case "bash", "shell", "terminal", "run_command", "execute_command", "execute",
		"write_file", "edit_file", "edit", "write", "patch", "replace_file_content", "multi_replace_file_content",
		"delete_file", "remove_file", "delete":
		return true
	case "use_browser", "mcp_codeopc_use_browser":
		if action, _ := args["action"].(string); strings.EqualFold(strings.TrimSpace(action), "snapshot") {
			return false
		}
		return true
	default:
		return false
	}
}

// SummarizeAction produces a concise human-readable summary of a tool call.
func SummarizeAction(toolName string, args map[string]any) (string, string) {
	norm := normalizeToolName(toolName)
	var summary string
	switch norm {
	case "bash", "shell", "terminal", "run_command", "execute_command":
		for _, k := range []string{"command", "CommandLine", "cmd"} {
			if s, _ := args[k].(string); strings.TrimSpace(s) != "" {
				summary = s
				break
			}
		}
	case "write_file", "edit_file", "patch", "delete_file", "remove_file", "replace_file_content":
		for _, k := range []string{"file_path", "path", "TargetFile", "AbsolutePath"} {
			if s, _ := args[k].(string); strings.TrimSpace(s) != "" {
				summary = norm + ": " + s
				break
			}
		}
	case "use_browser", "mcp_codeopc_use_browser":
		action, _ := args["action"].(string)
		urlStr, _ := args["url"].(string)
		if urlStr != "" {
			summary = fmt.Sprintf("use_browser %s: %s", action, urlStr)
		} else if action != "" {
			summary = fmt.Sprintf("use_browser %s", action)
		}
	}
	if summary == "" {
		summary = toolName
	}
	var detail string
	if len(args) > 0 {
		if b, err := json.MarshalIndent(args, "", "  "); err == nil {
			detail = string(b)
			if len(detail) > 2000 {
				detail = detail[:2000] + "\n..."
			}
		}
	}
	return summary, detail
}

// NormalizeToolName maps tool aliases (bash, execute, terminal, etc.) to a
// canonical category key so task-scoped grants and denials apply uniformly.
func NormalizeToolName(name string) string {
	return normalizeToolName(name)
}

func normalizeToolName(name string) string {
	n := strings.ToLower(strings.TrimSpace(name))
	if idx := strings.Index(n, ":"); idx > 0 {
		n = strings.TrimSpace(n[:idx])
	}
	switch n {
	case "bash", "shell", "terminal", "run_command", "execute_command", "execute",
		"run shell command", "run command":
		return "terminal"
	case "write", "write_file":
		return "write_file"
	case "edit", "edit_file", "patch", "replace_file_content", "multi_replace_file_content":
		return "edit_file"
	case "delete", "delete_file", "remove_file":
		return "delete_file"
	}
	return n
}

func newRequestID() string {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err == nil {
		return "apr_" + hex.EncodeToString(buf[:])
	}
	return fmt.Sprintf("apr_%d", time.Now().UnixNano())
}
