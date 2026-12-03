package multicacli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/multica-ai/multica/server/internal/cli"
	"github.com/multica-ai/multica/server/pkg/approval"
	"github.com/multica-ai/multica/server/pkg/browser"
)

var mcpCmd = &cobra.Command{
	Use:    "mcp",
	Short:  "Run the built-in CodeOPC stdio MCP server",
	Hidden: true,
	RunE:   runMCPServer,
}

type mcpToolSpec struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

func codeopcMCPTools() []mcpToolSpec {
	tools := []mcpToolSpec{
		{
			Name:        "get_workspace",
			Description: "Get current CodeOPC workspace metadata (name, slug, settings).",
			InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
		},
		{
			Name:        "list_projects",
			Description: "List projects in the current CodeOPC workspace.",
			InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
		},
		{
			Name:        "get_project",
			Description: "Get details of a CodeOPC project by UUID.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"id": map[string]any{"type": "string", "description": "Project UUID"},
				},
				"required": []string{"id"},
			},
		},
		{
			Name:        "project_resource_add",
			Description: "Attach a repository (github_repo) or local directory (local_directory) resource to a CodeOPC project.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"project_id":     map[string]any{"type": "string", "description": "Project UUID"},
					"type":           map[string]any{"type": "string", "description": "Resource type: github_repo or local_directory"},
					"url":            map[string]any{"type": "string", "description": "Git repository URL (for github_repo)"},
					"ref":            map[string]any{"type": "string", "description": "Optional branch, tag, or commit SHA (for github_repo)"},
					"local_path":     map[string]any{"type": "string", "description": "Absolute local path (for local_directory)"},
					"daemon_id":      map[string]any{"type": "string", "description": "Daemon ID (for local_directory)"},
					"execution_mode": map[string]any{"type": "string", "description": "Optional execution mode: worktree or in_place (for local_directory)"},
				},
				"required": []string{"project_id", "type"},
			},
		},
		{
			Name:        "list_issues",
			Description: "List issues in the current CodeOPC workspace.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"status": map[string]any{"type": "string", "description": "Optional status filter (backlog, todo, in_progress, in_review, done, cancelled)"},
					"q":      map[string]any{"type": "string", "description": "Optional search query"},
					"limit":  map[string]any{"type": "integer", "description": "Maximum number of issues to return (default 50)"},
				},
			},
		},
		{
			Name:        "get_issue",
			Description: "Get full details of a CodeOPC issue by UUID or identifier (e.g. DP-30).",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"id": map[string]any{"type": "string", "description": "Issue UUID or identifier"},
				},
				"required": []string{"id"},
			},
		},
		{
			Name:        "create_issue",
			Description: "Create a new issue in the current CodeOPC workspace.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"title":       map[string]any{"type": "string", "description": "Issue title"},
					"description": map[string]any{"type": "string", "description": "Markdown issue description"},
					"project_id":  map[string]any{"type": "string", "description": "Optional project UUID"},
					"status":      map[string]any{"type": "string", "description": "Optional status (default todo)"},
					"priority":    map[string]any{"type": "string", "description": "Optional priority (none, low, medium, high, urgent)"},
					"assignee_id": map[string]any{"type": "string", "description": "Optional assignee UUID"},
				},
				"required": []string{"title"},
			},
		},
		{
			Name:        "update_issue",
			Description: "Update an existing CodeOPC issue (status, title, description, priority, project_id, assignee_id).",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"id":          map[string]any{"type": "string", "description": "Issue UUID or identifier"},
					"title":       map[string]any{"type": "string"},
					"description": map[string]any{"type": "string"},
					"status":      map[string]any{"type": "string"},
					"priority":    map[string]any{"type": "string"},
					"project_id":  map[string]any{"type": "string"},
					"assignee_id": map[string]any{"type": "string"},
				},
				"required": []string{"id"},
			},
		},
		{
			Name:        "list_comments",
			Description: "List comments on a CodeOPC issue.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"issue_id": map[string]any{"type": "string", "description": "Issue UUID or identifier"},
				},
				"required": []string{"issue_id"},
			},
		},
		{
			Name:        "add_comment",
			Description: "Add a comment to a CodeOPC issue.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"issue_id":  map[string]any{"type": "string", "description": "Issue UUID or identifier"},
					"content":   map[string]any{"type": "string", "description": "Markdown comment body"},
					"parent_id": map[string]any{"type": "string", "description": "Optional parent comment UUID for threaded replies"},
				},
				"required": []string{"issue_id", "content"},
			},
		},
		{
			Name:        "list_members",
			Description: "List members in the current CodeOPC workspace.",
			InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
		},
		{
			Name:        "list_agents",
			Description: "List agents in the current CodeOPC workspace.",
			InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
		},
		{
			Name:        "squad_activity",
			Description: "Record a squad leader evaluation decision (action, no_action, or failed) on an issue timeline.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"issue_id": map[string]any{"type": "string", "description": "Issue ID or identifier (e.g. ENG-42)"},
					"outcome":  map[string]any{"type": "string", "enum": []string{"action", "no_action", "failed"}, "description": "Evaluation outcome"},
					"reason":   map[string]any{"type": "string", "description": "Short explanation for the evaluation decision"},
				},
				"required": []string{"issue_id", "outcome"},
			},
		},
		{
			Name:        "upload_attachment",
			Description: "Upload a local file as a CodeOPC attachment and return its attachment ID and markdown snippet.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"path": map[string]any{"type": "string", "description": "Local file path to upload"},
				},
				"required": []string{"path"},
			},
		},
	}
	if os.Getenv("CODEOPC_BROWSER_ENABLED") == "1" {
		tools = append(tools, mcpToolSpec{
			Name:        "use_browser",
			Description: "Control a persistent visible Chrome/Edge browser window to open URLs, inspect interactive elements, click, type, select, scroll, wait, run JS, or take screenshots. Keep the browser open after finishing; only call action=close when the user explicitly asks to close it.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"action": map[string]any{
						"type":        "string",
						"enum":        []string{"open", "snapshot", "click", "type", "select", "scroll", "wait", "eval", "screenshot", "close"},
						"description": "Browser action to perform",
					},
					"url":        map[string]any{"type": "string", "description": "Target URL for action=open"},
					"selector":   map[string]any{"type": "string", "description": "CSS selector for click/type/select/wait"},
					"ref":        map[string]any{"type": "integer", "description": "Element ref index from snapshot for click/type/select"},
					"text":       map[string]any{"type": "string", "description": "Text to type for action=type"},
					"clear":      map[string]any{"type": "boolean", "description": "Clear input before typing (default true)"},
					"submit":     map[string]any{"type": "boolean", "description": "Press Enter after typing (default false)"},
					"value":      map[string]any{"type": "string", "description": "Option value for action=select"},
					"direction":  map[string]any{"type": "string", "enum": []string{"up", "down", "top", "bottom"}, "description": "Scroll direction"},
					"pixels":     map[string]any{"type": "integer", "description": "Scroll distance in pixels (default 600)"},
					"ms":         map[string]any{"type": "integer", "description": "Wait duration in milliseconds for action=wait"},
					"script":     map[string]any{"type": "string", "description": "JavaScript expression to evaluate for action=eval"},
					"full_page":  map[string]any{"type": "boolean", "description": "Capture full page for action=screenshot"},
					"headless":   map[string]any{"type": "boolean", "description": "Run headless instead of visible window (default false)"},
					"timeout_ms": map[string]any{"type": "integer", "description": "Action timeout in milliseconds (default 30000)"},
				},
				"required": []string{"action"},
			},
		})
	}
	if os.Getenv("CODEOPC_REQUIRE_APPROVAL") == "1" {
		tools = append(tools, mcpToolSpec{
			Name:        "permission_prompt",
			Description: "Internal host-user permission prompt bridge for guest invocations.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tool_name": map[string]any{"type": "string"},
					"input":     map[string]any{"type": "object"},
				},
				"required": []string{"tool_name", "input"},
			},
		})
	}
	return tools
}

func runMCPServer(cmd *cobra.Command, _ []string) error {
	serverURL := firstNonEmptyEnv("CODEOPC_SERVER_URL", "CODEOPC_SERVER_URL")
	token := firstNonEmptyEnv("CODEOPC_TOKEN", "CODEOPC_TASK_TOKEN", "CODEOPC_USER_TOKEN")
	wsID := firstNonEmptyEnv("CODEOPC_WORKSPACE_ID", "CODEOPC_WORKSPACE_ID")

	var client *cli.APIClient
	if serverURL != "" && token != "" {
		client = cli.NewAPIClient(serverURL, wsID, token)
	} else {
		var err error
		client, err = newAPIClient(cmd)
		if err != nil {
			return err
		}
		if wsID == "" {
			wsID = client.WorkspaceID
		}
	}

	return serveMCPStdio(context.Background(), os.Stdin, os.Stdout, client, wsID)
}

func firstNonEmptyEnv(keys ...string) string {
	for _, k := range keys {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			return v
		}
	}
	return ""
}

func serveMCPStdio(ctx context.Context, in io.Reader, out io.Writer, client *cli.APIClient, wsID string) error {
	reader := bufio.NewReaderSize(in, 4*1024*1024)
	var browserMgr *browser.Manager
	if os.Getenv("CODEOPC_BROWSER_ENABLED") == "1" && strings.TrimSpace(os.Getenv("CODEOPC_DAEMON_PORT")) == "" {
		browserMgr = browser.DefaultPool.Get(os.Getenv("CODEOPC_BROWSER_SESSION_KEY"))
	}
	enc := json.NewEncoder(out)

	for {
		line, err := reader.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			var req struct {
				JSONRPC string          `json:"jsonrpc"`
				ID      json.RawMessage `json:"id"`
				Method  string          `json:"method"`
				Params  json.RawMessage `json:"params"`
			}
			if uerr := json.Unmarshal(bytes.TrimSpace(line), &req); uerr == nil && req.Method != "" {
				if len(req.ID) == 0 || string(bytes.TrimSpace(req.ID)) == "null" {
					// Notification: no response expected.
					if err != nil {
						return nil
					}
					continue
				}
				resp := handleMCPRequest(ctx, client, wsID, browserMgr, req.ID, req.Method, req.Params)
				if werr := enc.Encode(resp); werr != nil {
					return werr
				}
			}
		}
		if err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
	}
}

func handleMCPRequest(ctx context.Context, client *cli.APIClient, wsID string, browserMgr *browser.Manager, id json.RawMessage, method string, params json.RawMessage) map[string]any {
	switch method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(params, &p)
		proto := strings.TrimSpace(p.ProtocolVersion)
		if proto == "" {
			proto = "2025-03-26"
		}
		return map[string]any{
			"jsonrpc": "2.0",
			"id":      id,
			"result": map[string]any{
				"protocolVersion": proto,
				"capabilities": map[string]any{
					"tools": map[string]any{},
				},
				"serverInfo": map[string]any{
					"name":    "codeopc",
					"version": "1.0.0",
				},
			},
		}
	case "ping":
		return map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{}}
	case "tools/list":
		return map[string]any{
			"jsonrpc": "2.0",
			"id":      id,
			"result": map[string]any{
				"tools": codeopcMCPTools(),
			},
		}
	case "tools/call":
		var p struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return mcpJSONRPCError(id, -32602, "invalid params: "+err.Error())
		}
		callCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		text, isErr := dispatchMCPTool(callCtx, client, wsID, browserMgr, p.Name, p.Arguments)
		return map[string]any{
			"jsonrpc": "2.0",
			"id":      id,
			"result": map[string]any{
				"content": []map[string]any{
					{"type": "text", "text": text},
				},
				"isError": isErr,
			},
		}
	default:
		return mcpJSONRPCError(id, -32601, fmt.Sprintf("method not found: %s", method))
	}
}

func mcpJSONRPCError(id json.RawMessage, code int, msg string) map[string]any {
	return map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"error": map[string]any{
			"code":    code,
			"message": msg,
		},
	}
}

func dispatchMCPTool(ctx context.Context, client *cli.APIClient, wsID string, browserMgr *browser.Manager, name string, args map[string]any) (string, bool) {
	str := func(k string) string {
		if args == nil {
			return ""
		}
		v, _ := args[k].(string)
		return strings.TrimSpace(v)
	}

	var rawOut any
	var err error
	switch name {
	case "get_workspace":
		if wsID == "" {
			return "workspace_id is not configured", true
		}
		err = client.GetJSON(ctx, "/api/workspaces/"+url.PathEscape(wsID), &rawOut)
	case "list_projects":
		err = client.GetJSON(ctx, "/api/projects", &rawOut)
	case "get_project":
		id := str("id")
		if id == "" {
			return "id is required", true
		}
		err = client.GetJSON(ctx, "/api/projects/"+url.PathEscape(id), &rawOut)
	case "project_resource_add":
		pid := str("project_id")
		rtype := str("type")
		if pid == "" || rtype == "" {
			return "project_id and type are required", true
		}
		ref := map[string]any{}
		if rtype == "github_repo" {
			u := str("url")
			if u == "" {
				return "url is required for github_repo", true
			}
			ref["url"] = u
			if branch := str("ref"); branch != "" {
				ref["ref"] = branch
			}
		} else if rtype == "local_directory" {
			lp := str("local_path")
			did := str("daemon_id")
			if lp == "" || did == "" {
				return "local_path and daemon_id are required for local_directory", true
			}
			ref["local_path"] = lp
			ref["daemon_id"] = did
			if mode := str("execution_mode"); mode != "" {
				ref["execution_mode"] = mode
			}
		}
		err = client.PostJSON(ctx, "/api/projects/"+url.PathEscape(pid)+"/resources", map[string]any{
			"resource_type": rtype,
			"resource_ref":  ref,
		}, &rawOut)
	case "list_issues":
		q := url.Values{}
		if st := str("status"); st != "" {
			q.Set("status", st)
		}
		if search := str("q"); search != "" {
			q.Set("q", search)
		}
		if args != nil {
			if lim, ok := args["limit"].(float64); ok && lim > 0 {
				q.Set("limit", fmt.Sprintf("%d", int(lim)))
			}
		}
		if q.Get("limit") == "" {
			q.Set("limit", "50")
		}
		err = client.GetJSON(ctx, "/api/issues?"+q.Encode(), &rawOut)
	case "get_issue":
		id := str("id")
		if id == "" {
			return "id is required", true
		}
		err = client.GetJSON(ctx, "/api/issues/"+url.PathEscape(id), &rawOut)
	case "create_issue":
		title := str("title")
		if title == "" {
			return "title is required", true
		}
		payload := map[string]any{"title": title}
		for _, k := range []string{"description", "project_id", "status", "priority", "assignee_id"} {
			if v := str(k); v != "" {
				payload[k] = v
			}
		}
		err = client.PostJSON(ctx, "/api/issues", payload, &rawOut)
	case "update_issue":
		id := str("id")
		if id == "" {
			return "id is required", true
		}
		payload := map[string]any{}
		for _, k := range []string{"title", "description", "status", "priority", "project_id", "assignee_id"} {
			if v := str(k); v != "" {
				payload[k] = v
			}
		}
		err = client.PatchJSON(ctx, "/api/issues/"+url.PathEscape(id), payload, &rawOut)
	case "list_comments":
		issueID := str("issue_id")
		if issueID == "" {
			return "issue_id is required", true
		}
		err = client.GetJSON(ctx, "/api/issues/"+url.PathEscape(issueID)+"/comments", &rawOut)
	case "add_comment":
		issueID := str("issue_id")
		content := str("content")
		if issueID == "" || content == "" {
			return "issue_id and content are required", true
		}
		payload := map[string]any{"content": content}
		if parentID := str("parent_id"); parentID != "" {
			payload["parent_id"] = parentID
		}
		err = client.PostJSON(ctx, "/api/issues/"+url.PathEscape(issueID)+"/comments", payload, &rawOut)
	case "list_members":
		if wsID == "" {
			return "workspace_id is not configured", true
		}
		err = client.GetJSON(ctx, "/api/workspaces/"+url.PathEscape(wsID)+"/members", &rawOut)
	case "list_agents":
		err = client.GetJSON(ctx, "/api/agents", &rawOut)
	case "squad_activity":
		issueID := str("issue_id")
		outcome := str("outcome")
		if issueID == "" || outcome == "" {
			return "issue_id and outcome are required", true
		}
		if outcome != "action" && outcome != "no_action" && outcome != "failed" {
			return fmt.Sprintf("invalid outcome %q; valid values: action, no_action, failed", outcome), true
		}
		issueRef, resolveErr := resolveIssueRef(ctx, client, issueID)
		if resolveErr != nil {
			return fmt.Sprintf("resolve issue: %v", resolveErr), true
		}
		payload := map[string]any{
			"outcome": outcome,
			"reason":  str("reason"),
		}
		err = client.PostJSON(ctx, "/api/issues/"+url.PathEscape(issueRef.ID)+"/squad-evaluated", payload, &rawOut)
	case "use_browser":
		if os.Getenv("CODEOPC_BROWSER_ENABLED") != "1" {
			return "use_browser is disabled for this agent", true
		}
		wd, _ := os.Getwd()
		if port := strings.TrimSpace(os.Getenv("CODEOPC_DAEMON_PORT")); port != "" {
			return callDaemonBrowser(ctx, port, os.Getenv("CODEOPC_BROWSER_SESSION_KEY"), wd, args)
		}
		if browserMgr == nil {
			browserMgr = browser.DefaultPool.Get(os.Getenv("CODEOPC_BROWSER_SESSION_KEY"))
		}
		out, bErr := browserMgr.UseBrowser(ctx, wd, args)
		if bErr != nil {
			return bErr.Error(), true
		}
		return out, false
	case "permission_prompt":
		toolName := str("tool_name")
		rawInput, _ := args["input"].(map[string]any)
		if rawInput == nil {
			rawInput = map[string]any{}
		}
		if !approval.IsDangerousTool(toolName, rawInput) {
			b, _ := json.Marshal(map[string]any{"behavior": "allow", "updatedInput": rawInput})
			return string(b), false
		}
		summary, detail := approval.SummarizeAction(toolName, rawInput)
		req := approval.Request{
			TaskID:        firstNonEmptyEnv("CODEOPC_TASK_ID", "CODEOPC_TASK_ID"),
			AgentName:     os.Getenv("CODEOPC_AGENT_NAME"),
			InitiatorID:   os.Getenv("CODEOPC_INITIATOR_ID"),
			InitiatorName: os.Getenv("CODEOPC_INITIATOR_NAME"),
			Tool:          toolName,
			Summary:       summary,
			Detail:        detail,
		}
		var dec approval.Decision
		var decErr error
		if port := strings.TrimSpace(os.Getenv("CODEOPC_DAEMON_PORT")); port != "" {
			dec, decErr = callDaemonApproval(ctx, port, req)
		} else {
			dec, decErr = approval.DefaultBroker.Request(ctx, req)
		}
		if decErr == nil && dec.Allowed {
			b, _ := json.Marshal(map[string]any{"behavior": "allow", "updatedInput": rawInput})
			return string(b), false
		}
		msg := "permission denied by host user"
		if decErr != nil {
			msg = "approval failed: " + decErr.Error()
		} else if dec.Reason != "" {
			msg = "permission denied by host user: " + dec.Reason
		}
		b, _ := json.Marshal(map[string]any{"behavior": "deny", "message": msg})
		return string(b), false
	case "upload_attachment":
		p := str("path")
		if p == "" {
			return "path is required", true
		}
		absPath, absErr := filepath.Abs(p)
		if absErr != nil {
			return absErr.Error(), true
		}
		data, readErr := os.ReadFile(absPath)
		if readErr != nil {
			return readErr.Error(), true
		}
		taskID := firstNonEmptyEnv("CODEOPC_TASK_ID", "CODEOPC_TASK_ID")
		if taskID == "" {
			taskID = client.TaskID
		}
		if taskID == "" {
			return "CODEOPC_TASK_ID is required to upload an attachment", true
		}
		att, upErr := client.UploadChatAttachment(ctx, data, absPath, taskID)
		if upErr != nil {
			err = upErr
		} else {
			filename := filepath.Base(absPath)
			rawOut = map[string]any{
				"id":           att.ID,
				"filename":     filename,
				"markdown_url": att.MarkdownURL,
				"markdown":     attachmentMarkdown(filename, att.ContentType, att.MarkdownURL),
			}
		}
	default:
		return fmt.Sprintf("unknown tool: %s", name), true
	}

	if err != nil {
		return err.Error(), true
	}
	b, merr := json.MarshalIndent(rawOut, "", "  ")
	if merr != nil {
		return fmt.Sprintf("%v", rawOut), false
	}
	return string(b), false
}

func callDaemonBrowser(ctx context.Context, port, sessionKey, workDir string, args map[string]any) (string, bool) {
	payload, err := json.Marshal(map[string]any{
		"session_key":      sessionKey,
		"work_dir":         workDir,
		"args":             args,
		"require_approval": os.Getenv("CODEOPC_REQUIRE_APPROVAL") == "1",
		"task_id":          firstNonEmptyEnv("CODEOPC_TASK_ID", "CODEOPC_TASK_ID"),
		"agent_name":       os.Getenv("CODEOPC_AGENT_NAME"),
		"initiator_id":     os.Getenv("CODEOPC_INITIATOR_ID"),
		"initiator_name":   os.Getenv("CODEOPC_INITIATOR_NAME"),
	})
	if err != nil {
		return err.Error(), true
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://127.0.0.1:"+port+"/browser/use", bytes.NewReader(payload))
	if err != nil {
		return err.Error(), true
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err.Error(), true
	}
	defer resp.Body.Close()
	var out struct {
		Output  string `json:"output"`
		IsError bool   `json:"is_error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return err.Error(), true
	}
	return out.Output, out.IsError
}

func callDaemonApproval(ctx context.Context, port string, reqBody approval.Request) (approval.Decision, error) {
	payload, err := json.Marshal(reqBody)
	if err != nil {
		return approval.Decision{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://127.0.0.1:"+port+"/approval/request", bytes.NewReader(payload))
	if err != nil {
		return approval.Decision{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return approval.Decision{}, err
	}
	defer resp.Body.Close()
	var dec approval.Decision
	if err := json.NewDecoder(resp.Body).Decode(&dec); err != nil {
		return approval.Decision{}, err
	}
	return dec, nil
}
