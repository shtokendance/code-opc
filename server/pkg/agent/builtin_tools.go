package agent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

const (
	builtinMaxFileReadBytes   = 256 * 1024
	builtinMaxImageBytes      = 10 * 1024 * 1024
	builtinMaxToolOutputBytes = 64 * 1024
	builtinDefaultBashTimeout = 120 * time.Second
)

type builtinToolDef struct {
	Type     string              `json:"type"`
	Function builtinToolFunction `json:"function"`
}

type builtinToolFunction struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Parameters  map[string]any `json:"parameters"`
}

func builtinToolDefinitions(browserEnabled bool) []builtinToolDef {
	defs := []builtinToolDef{
		{
			Type: "function",
			Function: builtinToolFunction{
				Name:        "read_file",
				Description: "Read the contents of a file inside the workspace. Supports optional 1-based start_line and end_line.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"path":       map[string]any{"type": "string", "description": "Relative or absolute path within the workspace"},
						"start_line": map[string]any{"type": "integer", "description": "1-based start line (inclusive)"},
						"end_line":   map[string]any{"type": "integer", "description": "1-based end line (inclusive)"},
					},
					"required": []string{"path"},
				},
			},
		},
		{
			Type: "function",
			Function: builtinToolFunction{
				Name:        "read_image",
				Description: "Load an image (png, jpg, jpeg, webp, gif) from a local workspace path or a CodeOPC attachment ID so the vision model can inspect its contents.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"path":          map[string]any{"type": "string", "description": "Relative or absolute image path within the workspace"},
						"attachment_id": map[string]any{"type": "string", "description": "CodeOPC attachment ID to fetch directly from the server when the image is not on disk"},
					},
				},
			},
		},
		{
			Type: "function",
			Function: builtinToolFunction{
				Name:        "write_file",
				Description: "Create or overwrite a file inside the workspace. Parent directories are created automatically.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"path":    map[string]any{"type": "string", "description": "Path within the workspace"},
						"content": map[string]any{"type": "string", "description": "Full file contents to write"},
					},
					"required": []string{"path", "content"},
				},
			},
		},
		{
			Type: "function",
			Function: builtinToolFunction{
				Name:        "edit_file",
				Description: "Replace an exact text match in a file inside the workspace.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"path":     map[string]any{"type": "string", "description": "Path within the workspace"},
						"old_text": map[string]any{"type": "string", "description": "Exact existing text to replace"},
						"new_text": map[string]any{"type": "string", "description": "Replacement text"},
					},
					"required": []string{"path", "old_text", "new_text"},
				},
			},
		},
		{
			Type: "function",
			Function: builtinToolFunction{
				Name:        "list_dir",
				Description: "List files and subdirectories in a workspace directory.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"path": map[string]any{"type": "string", "description": "Directory path (defaults to workspace root '.')"},
					},
				},
			},
		},
		{
			Type: "function",
			Function: builtinToolFunction{
				Name:        "grep_search",
				Description: "Search for a text or regex pattern across files in the workspace.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"pattern": map[string]any{"type": "string", "description": "Search pattern (regex or plain text)"},
						"path":    map[string]any{"type": "string", "description": "Subdirectory or file to search (defaults to '.')"},
					},
					"required": []string{"pattern"},
				},
			},
		},
		{
			Type: "function",
			Function: builtinToolFunction{
				Name:        "bash",
				Description: "Execute a shell command in the workspace directory.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"command": map[string]any{"type": "string", "description": "Shell command to execute"},
					},
					"required": []string{"command"},
				},
			},
		},
		{
			Type: "function",
			Function: builtinToolFunction{
				Name:        "get_workspace",
				Description: "Fetch current CodeOPC workspace metadata (name, slug, settings).",
				Parameters: map[string]any{
					"type":       "object",
					"properties": map[string]any{},
				},
			},
		},
		{
			Type: "function",
			Function: builtinToolFunction{
				Name:        "list_projects",
				Description: "List projects in the current CodeOPC workspace.",
				Parameters: map[string]any{
					"type":       "object",
					"properties": map[string]any{},
				},
			},
		},
		{
			Type: "function",
			Function: builtinToolFunction{
				Name:        "list_issues",
				Description: "List issues in the current CodeOPC workspace.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"status": map[string]any{"type": "string", "description": "Optional status filter (e.g. backlog, todo, in_progress, in_review, done, cancelled)"},
						"q":      map[string]any{"type": "string", "description": "Optional search query"},
						"limit":  map[string]any{"type": "integer", "description": "Maximum number of issues to return (default 50)"},
					},
				},
			},
		},
		{
			Type: "function",
			Function: builtinToolFunction{
				Name:        "get_issue",
				Description: "Get full details of a CodeOPC issue by its UUID or identifier.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"id": map[string]any{"type": "string", "description": "Issue UUID or identifier (e.g. OPC-12)"},
					},
					"required": []string{"id"},
				},
			},
		},
		{
			Type: "function",
			Function: builtinToolFunction{
				Name:        "create_issue",
				Description: "Create a new issue in the current CodeOPC workspace.",
				Parameters: map[string]any{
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
		},
		{
			Type: "function",
			Function: builtinToolFunction{
				Name:        "get_project",
				Description: "Get details of a CodeOPC project by UUID.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"id": map[string]any{"type": "string", "description": "Project UUID"},
					},
					"required": []string{"id"},
				},
			},
		},
		{
			Type: "function",
			Function: builtinToolFunction{
				Name:        "project_resource_add",
				Description: "Attach a repository (github_repo) or local directory (local_directory) resource to a CodeOPC project.",
				Parameters: map[string]any{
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
		},
		{
			Type: "function",
			Function: builtinToolFunction{
				Name:        "update_issue",
				Description: "Update an existing CodeOPC issue (status, title, description, priority, project_id, assignee_id).",
				Parameters: map[string]any{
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
		},
		{
			Type: "function",
			Function: builtinToolFunction{
				Name:        "list_comments",
				Description: "List comments on a CodeOPC issue.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"issue_id": map[string]any{"type": "string", "description": "Issue UUID or identifier"},
					},
					"required": []string{"issue_id"},
				},
			},
		},
		{
			Type: "function",
			Function: builtinToolFunction{
				Name:        "add_comment",
				Description: "Add a comment to a CodeOPC issue.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"issue_id":  map[string]any{"type": "string", "description": "Issue UUID or identifier"},
						"content":   map[string]any{"type": "string", "description": "Markdown comment body"},
						"parent_id": map[string]any{"type": "string", "description": "Optional parent comment UUID for threaded replies"},
					},
					"required": []string{"issue_id", "content"},
				},
			},
		},
		{
			Type: "function",
			Function: builtinToolFunction{
				Name:        "list_members",
				Description: "List members in the current CodeOPC workspace.",
				Parameters: map[string]any{
					"type":       "object",
					"properties": map[string]any{},
				},
			},
		},
		{
			Type: "function",
			Function: builtinToolFunction{
				Name:        "list_agents",
				Description: "List agents in the current CodeOPC workspace.",
				Parameters: map[string]any{
					"type":       "object",
					"properties": map[string]any{},
				},
			},
		},
		{
			Type: "function",
			Function: builtinToolFunction{
				Name:        "upload_attachment",
				Description: "Upload a local file inside the workspace as a CodeOPC attachment and return its attachment metadata.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"path": map[string]any{"type": "string", "description": "Local file path within the workspace"},
					},
					"required": []string{"path"},
				},
			},
		},
	}
	if browserEnabled {
		defs = append(defs, builtinToolDef{
			Type: "function",
			Function: builtinToolFunction{
				Name:        "use_browser",
				Description: "Control a persistent visible Chrome/Edge browser window to open URLs, inspect interactive elements, click, type, select, scroll, wait, run JS, or take screenshots. Keep the browser open after finishing; only call action=close when the user explicitly asks to close it.",
				Parameters: map[string]any{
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
			},
		})
	}
	return defs
}

func resolveWorkspacePath(cwd, rawPath string) (string, error) {
	if strings.TrimSpace(cwd) == "" {
		return "", fmt.Errorf("workspace cwd is empty")
	}
	absCwd, err := filepath.Abs(cwd)
	if err != nil {
		return "", err
	}
	target := strings.TrimSpace(rawPath)
	if target == "" || target == "." {
		return absCwd, nil
	}
	var joined string
	if filepath.IsAbs(target) {
		joined = filepath.Clean(target)
	} else {
		joined = filepath.Clean(filepath.Join(absCwd, target))
	}
	rel, err := filepath.Rel(absCwd, joined)
	if err != nil {
		return "", err
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path %q escapes workspace %q", rawPath, absCwd)
	}
	return joined, nil
}

func truncateToolOutput(s string) string {
	if len(s) <= builtinMaxToolOutputBytes {
		return s
	}
	return s[:builtinMaxToolOutputBytes] + "\n... (output truncated)"
}

func executeBuiltinTool(ctx context.Context, opts ExecOptions, name string, args map[string]any) string {
	if err := checkToolApproval(ctx, opts, name, args); err != nil {
		return "error: " + err.Error()
	}
	switch name {
	case "read_file":
		return toolReadFile(opts.Cwd, args)
	case "read_image":
		_, resolved, byteLen, err := readBuiltinImageDataURI(ctx, opts, args)
		if err != nil {
			return "error: " + err.Error()
		}
		return fmt.Sprintf("image loaded for visual inspection: %s (%d bytes)", resolved, byteLen)
	case "write_file":
		return toolWriteFile(opts.Cwd, args)
	case "edit_file":
		return toolEditFile(opts.Cwd, args)
	case "list_dir":
		return toolListDir(opts.Cwd, args)
	case "grep_search":
		return toolGrepSearch(opts.Cwd, args)
	case "bash":
		return toolBash(ctx, opts.Cwd, args)
	case "get_workspace":
		wsID := strings.TrimSpace(opts.MulticaWorkspaceID)
		if wsID == "" {
			return "error: workspace id is not configured"
		}
		return doBuiltinPlatformRequest(ctx, opts, http.MethodGet, "/api/workspaces/"+url.PathEscape(wsID), nil)
	case "list_projects":
		return doBuiltinPlatformRequest(ctx, opts, http.MethodGet, "/api/projects", nil)
	case "list_issues":
		q := url.Values{}
		if st := strings.TrimSpace(stringArg(args, "status")); st != "" {
			q.Set("status", st)
		}
		if search := strings.TrimSpace(stringArg(args, "q")); search != "" {
			q.Set("q", search)
		}
		if limit := intArg(args, "limit"); limit > 0 {
			q.Set("limit", fmt.Sprintf("%d", limit))
		} else {
			q.Set("limit", "50")
		}
		path := "/api/issues"
		if encoded := q.Encode(); encoded != "" {
			path += "?" + encoded
		}
		return doBuiltinPlatformRequest(ctx, opts, http.MethodGet, path, nil)
	case "get_issue":
		id := strings.TrimSpace(stringArg(args, "id"))
		if id == "" {
			return "error: id is required"
		}
		return doBuiltinPlatformRequest(ctx, opts, http.MethodGet, "/api/issues/"+url.PathEscape(id), nil)
	case "create_issue":
		title := strings.TrimSpace(stringArg(args, "title"))
		if title == "" {
			return "error: title is required"
		}
		payload := map[string]any{"title": title}
		if desc := stringArg(args, "description"); strings.TrimSpace(desc) != "" {
			payload["description"] = desc
		}
		if pid := strings.TrimSpace(stringArg(args, "project_id")); pid != "" {
			payload["project_id"] = pid
		}
		if st := strings.TrimSpace(stringArg(args, "status")); st != "" {
			payload["status"] = st
		}
		if prio := strings.TrimSpace(stringArg(args, "priority")); prio != "" {
			payload["priority"] = prio
		}
		if aid := strings.TrimSpace(stringArg(args, "assignee_id")); aid != "" {
			payload["assignee_id"] = aid
		}
		return doBuiltinPlatformRequest(ctx, opts, http.MethodPost, "/api/issues", payload)
	case "get_project":
		id := strings.TrimSpace(stringArg(args, "id"))
		if id == "" {
			return "error: id is required"
		}
		return doBuiltinPlatformRequest(ctx, opts, http.MethodGet, "/api/projects/"+url.PathEscape(id), nil)
	case "project_resource_add":
		pid := strings.TrimSpace(stringArg(args, "project_id"))
		rtype := strings.TrimSpace(stringArg(args, "type"))
		if pid == "" || rtype == "" {
			return "error: project_id and type are required"
		}
		ref := map[string]any{}
		if rtype == "github_repo" {
			u := strings.TrimSpace(stringArg(args, "url"))
			if u == "" {
				return "error: url is required for github_repo"
			}
			ref["url"] = u
			if branch := strings.TrimSpace(stringArg(args, "ref")); branch != "" {
				ref["ref"] = branch
			}
		} else if rtype == "local_directory" {
			lp := strings.TrimSpace(stringArg(args, "local_path"))
			did := strings.TrimSpace(stringArg(args, "daemon_id"))
			if lp == "" || did == "" {
				return "error: local_path and daemon_id are required for local_directory"
			}
			ref["local_path"] = lp
			ref["daemon_id"] = did
			if mode := strings.TrimSpace(stringArg(args, "execution_mode")); mode != "" {
				ref["execution_mode"] = mode
			}
		}
		return doBuiltinPlatformRequest(ctx, opts, http.MethodPost, "/api/projects/"+url.PathEscape(pid)+"/resources", map[string]any{
			"resource_type": rtype,
			"resource_ref":  ref,
		})
	case "update_issue":
		id := strings.TrimSpace(stringArg(args, "id"))
		if id == "" {
			return "error: id is required"
		}
		payload := map[string]any{}
		for _, k := range []string{"title", "description", "status", "priority", "project_id", "assignee_id"} {
			if v := strings.TrimSpace(stringArg(args, k)); v != "" {
				payload[k] = v
			}
		}
		return doBuiltinPlatformRequest(ctx, opts, http.MethodPatch, "/api/issues/"+url.PathEscape(id), payload)
	case "list_comments":
		issueID := strings.TrimSpace(stringArg(args, "issue_id"))
		if issueID == "" {
			return "error: issue_id is required"
		}
		return doBuiltinPlatformRequest(ctx, opts, http.MethodGet, "/api/issues/"+url.PathEscape(issueID)+"/comments", nil)
	case "add_comment":
		issueID := strings.TrimSpace(stringArg(args, "issue_id"))
		content := strings.TrimSpace(stringArg(args, "content"))
		if issueID == "" || content == "" {
			return "error: issue_id and content are required"
		}
		payload := map[string]any{"content": content}
		if parentID := strings.TrimSpace(stringArg(args, "parent_id")); parentID != "" {
			payload["parent_id"] = parentID
		}
		return doBuiltinPlatformRequest(ctx, opts, http.MethodPost, "/api/issues/"+url.PathEscape(issueID)+"/comments", payload)
	case "list_members":
		wsID := strings.TrimSpace(opts.MulticaWorkspaceID)
		if wsID == "" {
			return "error: workspace id is not configured"
		}
		return doBuiltinPlatformRequest(ctx, opts, http.MethodGet, "/api/workspaces/"+url.PathEscape(wsID)+"/members", nil)
	case "list_agents":
		return doBuiltinPlatformRequest(ctx, opts, http.MethodGet, "/api/agents", nil)
	case "upload_attachment":
		return toolBuiltinUploadAttachment(ctx, opts, stringArg(args, "path"))
	default:
		return fmt.Sprintf("error: unknown tool %q", name)
	}
}

func toolBuiltinUploadAttachment(ctx context.Context, opts ExecOptions, rawPath string) string {
	path, err := resolveWorkspacePath(opts.Cwd, rawPath)
	if err != nil {
		return "error: " + err.Error()
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "error: " + err.Error()
	}
	baseURL := strings.TrimRight(strings.TrimSpace(opts.MulticaServerURL), "/")
	if baseURL == "" || strings.TrimSpace(opts.TaskToken) == "" {
		return "error: CodeOPC server URL or task token is not configured"
	}
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("file", filepath.Base(path))
	if err != nil {
		return "error: " + err.Error()
	}
	if _, err := part.Write(data); err != nil {
		return "error: " + err.Error()
	}
	_ = writer.Close()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/api/attachments/upload", &body)
	if err != nil {
		return "error: " + err.Error()
	}
	req.Header.Set("Authorization", "Bearer "+opts.TaskToken)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	if wsID := strings.TrimSpace(opts.MulticaWorkspaceID); wsID != "" {
		req.Header.Set("X-Workspace-ID", wsID)
	}
	client := &http.Client{Timeout: 60 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "error: " + err.Error()
	}
	defer resp.Body.Close()
	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, builtinMaxToolOutputBytes+1))
	if err != nil {
		return "error: " + err.Error()
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Sprintf("error: HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(respBytes)))
	}
	return truncateToolOutput(string(respBytes))
}

func doBuiltinPlatformRequest(ctx context.Context, opts ExecOptions, method, path string, body any) string {
	baseURL := strings.TrimRight(strings.TrimSpace(opts.MulticaServerURL), "/")
	if baseURL == "" {
		return "error: CodeOPC server URL is not configured"
	}
	if strings.TrimSpace(opts.TaskToken) == "" {
		return "error: CodeOPC task token is not configured"
	}
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return "error: " + err.Error()
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, baseURL+path, reader)
	if err != nil {
		return "error: " + err.Error()
	}
	req.Header.Set("Authorization", "Bearer "+opts.TaskToken)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if wsID := strings.TrimSpace(opts.MulticaWorkspaceID); wsID != "" {
		req.Header.Set("X-Workspace-ID", wsID)
	}
	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "error: " + err.Error()
	}
	defer resp.Body.Close()
	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, builtinMaxToolOutputBytes+1))
	if err != nil {
		return "error: " + err.Error()
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Sprintf("error: HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(respBytes)))
	}
	return truncateToolOutput(string(respBytes))
}

func stringArg(args map[string]any, key string) string {
	v, _ := args[key].(string)
	return v
}

func intArg(args map[string]any, key string) int {
	switch v := args[key].(type) {
	case float64:
		return int(v)
	case int:
		return v
	case json.Number:
		n, _ := v.Int64()
		return int(n)
	default:
		return 0
	}
}

func readBuiltinImageDataURI(ctx context.Context, opts ExecOptions, args map[string]any) (string, string, int, error) {
	rawPath := strings.TrimSpace(stringArg(args, "path"))
	attachmentID := strings.TrimSpace(stringArg(args, "attachment_id"))

	if rawPath != "" {
		path, err := resolveWorkspacePath(opts.Cwd, rawPath)
		if err != nil {
			return "", "", 0, err
		}
		info, err := os.Stat(path)
		if err != nil {
			return "", "", 0, err
		}
		if info.Size() > builtinMaxImageBytes {
			return "", "", 0, fmt.Errorf("image exceeds %d bytes limit (%d bytes)", builtinMaxImageBytes, info.Size())
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return "", "", 0, err
		}
		dataURI, err := encodeBuiltinImageDataURI(data, path, "")
		if err != nil {
			return "", "", 0, err
		}
		return dataURI, path, len(data), nil
	}

	if attachmentID != "" {
		data, label, contentType, err := fetchBuiltinAttachmentImage(ctx, opts, attachmentID)
		if err != nil {
			return "", "", 0, err
		}
		dataURI, err := encodeBuiltinImageDataURI(data, label, contentType)
		if err != nil {
			return "", "", 0, err
		}
		return dataURI, label, len(data), nil
	}

	return "", "", 0, fmt.Errorf("either path or attachment_id is required")
}

func fetchBuiltinAttachmentImage(ctx context.Context, opts ExecOptions, attachmentID string) ([]byte, string, string, error) {
	baseURL := strings.TrimRight(strings.TrimSpace(opts.MulticaServerURL), "/")
	if baseURL == "" {
		return nil, "", "", fmt.Errorf("cannot fetch attachment %q: server URL is not configured", attachmentID)
	}
	if strings.TrimSpace(opts.TaskToken) == "" {
		return nil, "", "", fmt.Errorf("cannot fetch attachment %q: task token is not configured", attachmentID)
	}

	metaURL := baseURL + "/api/attachments/" + url.PathEscape(attachmentID)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, metaURL, nil)
	if err != nil {
		return nil, "", "", err
	}
	req.Header.Set("Authorization", "Bearer "+opts.TaskToken)
	if wsID := strings.TrimSpace(opts.MulticaWorkspaceID); wsID != "" {
		req.Header.Set("X-Workspace-ID", wsID)
	}

	client := &http.Client{Timeout: 60 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, "", "", fmt.Errorf("get attachment metadata: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, "", "", fmt.Errorf("get attachment %q failed (%d): %s", attachmentID, resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var meta struct {
		DownloadURL string `json:"download_url"`
		Filename    string `json:"filename"`
		ContentType string `json:"content_type"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&meta); err != nil {
		return nil, "", "", fmt.Errorf("decode attachment metadata: %w", err)
	}
	if strings.TrimSpace(meta.DownloadURL) == "" {
		return nil, "", "", fmt.Errorf("attachment %q has empty download_url", attachmentID)
	}

	dlReq, err := http.NewRequestWithContext(ctx, http.MethodGet, meta.DownloadURL, nil)
	if err != nil {
		return nil, "", "", err
	}
	dlResp, err := client.Do(dlReq)
	if err != nil {
		return nil, "", "", fmt.Errorf("download attachment %q: %w", attachmentID, err)
	}
	defer dlResp.Body.Close()

	if dlResp.StatusCode < 200 || dlResp.StatusCode >= 300 {
		return nil, "", "", fmt.Errorf("download attachment %q failed (%d)", attachmentID, dlResp.StatusCode)
	}

	data, err := io.ReadAll(io.LimitReader(dlResp.Body, builtinMaxImageBytes+1))
	if err != nil {
		return nil, "", "", fmt.Errorf("read attachment %q: %w", attachmentID, err)
	}
	if len(data) > builtinMaxImageBytes {
		return nil, "", "", fmt.Errorf("image exceeds %d bytes limit", builtinMaxImageBytes)
	}

	label := strings.TrimSpace(meta.Filename)
	if label == "" {
		label = "attachment:" + attachmentID
	}
	contentType := strings.TrimSpace(meta.ContentType)
	if contentType == "" {
		contentType = dlResp.Header.Get("Content-Type")
	}
	return data, label, contentType, nil
}

func encodeBuiltinImageDataURI(data []byte, filename, contentType string) (string, error) {
	mimeType := ""
	switch strings.ToLower(filepath.Ext(filename)) {
	case ".png":
		mimeType = "image/png"
	case ".jpg", ".jpeg":
		mimeType = "image/jpeg"
	case ".webp":
		mimeType = "image/webp"
	case ".gif":
		mimeType = "image/gif"
	default:
		if strings.HasPrefix(strings.ToLower(contentType), "image/") {
			mimeType = strings.SplitN(contentType, ";", 2)[0]
		} else {
			detected := http.DetectContentType(data)
			if strings.HasPrefix(detected, "image/") {
				mimeType = detected
			} else {
				return "", fmt.Errorf("unsupported image format: %s", detected)
			}
		}
	}
	return fmt.Sprintf("data:%s;base64,%s", mimeType, base64.StdEncoding.EncodeToString(data)), nil
}

func toolReadFile(cwd string, args map[string]any) string {
	path, err := resolveWorkspacePath(cwd, stringArg(args, "path"))
	if err != nil {
		return "error: " + err.Error()
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "error: " + err.Error()
	}
	if len(data) > builtinMaxFileReadBytes && intArg(args, "end_line") == 0 {
		data = data[:builtinMaxFileReadBytes]
	}
	lines := strings.Split(string(data), "\n")
	start := intArg(args, "start_line")
	end := intArg(args, "end_line")
	if start < 1 {
		start = 1
	}
	if end <= 0 || end > len(lines) {
		end = len(lines)
	}
	if start > end {
		return ""
	}
	var b strings.Builder
	for i := start; i <= end; i++ {
		fmt.Fprintf(&b, "%d: %s\n", i, lines[i-1])
	}
	return truncateToolOutput(b.String())
}

func toolWriteFile(cwd string, args map[string]any) string {
	path, err := resolveWorkspacePath(cwd, stringArg(args, "path"))
	if err != nil {
		return "error: " + err.Error()
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "error: " + err.Error()
	}
	content := stringArg(args, "content")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		return "error: " + err.Error()
	}
	return fmt.Sprintf("wrote %d bytes to %s", len(content), stringArg(args, "path"))
}

func toolEditFile(cwd string, args map[string]any) string {
	path, err := resolveWorkspacePath(cwd, stringArg(args, "path"))
	if err != nil {
		return "error: " + err.Error()
	}
	oldText := stringArg(args, "old_text")
	newText := stringArg(args, "new_text")
	if oldText == "" {
		return "error: old_text must not be empty"
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "error: " + err.Error()
	}
	content := string(raw)
	count := strings.Count(content, oldText)
	if count == 0 {
		return "error: old_text not found in file"
	}
	if count > 1 {
		return fmt.Sprintf("error: old_text matched %d times; provide more context to make it unique", count)
	}
	updated := strings.Replace(content, oldText, newText, 1)
	if err := os.WriteFile(path, []byte(updated), 0o644); err != nil {
		return "error: " + err.Error()
	}
	return fmt.Sprintf("updated %s", stringArg(args, "path"))
}

func toolListDir(cwd string, args map[string]any) string {
	dir, err := resolveWorkspacePath(cwd, stringArg(args, "path"))
	if err != nil {
		return "error: " + err.Error()
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "error: " + err.Error()
	}
	var b strings.Builder
	for i, entry := range entries {
		if i >= 200 {
			fmt.Fprintf(&b, "... (%d more entries)\n", len(entries)-i)
			break
		}
		suffix := ""
		if entry.IsDir() {
			suffix = "/"
		}
		fmt.Fprintf(&b, "%s%s\n", entry.Name(), suffix)
	}
	return truncateToolOutput(b.String())
}

func toolGrepSearch(cwd string, args map[string]any) string {
	pattern := stringArg(args, "pattern")
	if pattern == "" {
		return "error: pattern is required"
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		re = regexp.MustCompile(regexp.QuoteMeta(pattern))
	}
	root, err := resolveWorkspacePath(cwd, stringArg(args, "path"))
	if err != nil {
		return "error: " + err.Error()
	}
	var b strings.Builder
	matches := 0
	const maxMatches = 100
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if d.IsDir() {
			name := d.Name()
			if name == ".git" || name == "node_modules" || name == ".next" || name == "dist" {
				return filepath.SkipDir
			}
			return nil
		}
		info, err := d.Info()
		if err != nil || info.Size() > 512*1024 {
			return nil
		}
		f, err := os.Open(p)
		if err != nil {
			return nil
		}
		defer f.Close()
		rel, _ := filepath.Rel(cwd, p)
		scanner := bufio.NewScanner(f)
		lineNum := 0
		for scanner.Scan() {
			lineNum++
			line := scanner.Text()
			if re.MatchString(line) {
				fmt.Fprintf(&b, "%s:%d: %s\n", rel, lineNum, line)
				matches++
				if matches >= maxMatches {
					return fs.SkipAll
				}
			}
		}
		return nil
	})
	if matches == 0 {
		return "no matches found"
	}
	return truncateToolOutput(b.String())
}

func validateBuiltinBashCommand(command string) error {
	lower := strings.ToLower(command)
	if strings.Contains(lower, "daemon.id") ||
		strings.Contains(lower, "daemon.pid") ||
		strings.Contains(lower, "daemon.log") {
		return fmt.Errorf("access to daemon state files is not permitted")
	}
	if strings.Contains(lower, "config.json") &&
		(strings.Contains(lower, ".codeopc") ||
			strings.Contains(lower, ".multica") ||
			strings.Contains(lower, "codeopc") ||
			strings.Contains(lower, "multica") ||
			strings.Contains(lower, "profiles")) {
		return fmt.Errorf("access to client configuration files is not permitted")
	}
	return nil
}

func toolBash(ctx context.Context, cwd string, args map[string]any) string {
	command := strings.TrimSpace(stringArg(args, "command"))
	if command == "" {
		return "error: command is required"
	}
	if err := validateBuiltinBashCommand(command); err != nil {
		return "error: " + err.Error()
	}
	runCtx, cancel := context.WithTimeout(ctx, builtinDefaultBashTimeout)
	defer cancel()

	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmdExe := resolveWindowsCmdExe()
		cmd = exec.CommandContext(runCtx, cmdExe, "/C", "chcp 65001 >nul & "+command)
		if sysDir := filepath.Dir(cmdExe); filepath.IsAbs(sysDir) {
			cmd.Env = ensurePathContainsDir(os.Environ(), sysDir)
		}
	} else {
		shell := os.Getenv("SHELL")
		if shell == "" {
			shell = "/bin/sh"
		}
		cmd = exec.CommandContext(runCtx, shell, "-c", command)
	}
	cmd.Dir = cwd
	hideAgentWindow(cmd)
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	err := cmd.Run()
	out := truncateToolOutput(buf.String())
	if err != nil {
		if out == "" {
			return "error: " + err.Error()
		}
		return fmt.Sprintf("%s\n[exit error: %v]", out, err)
	}
	if out == "" {
		return "(command succeeded with no output)"
	}
	return out
}

func resolveWindowsCmdExe() string {
	candidates := []string{strings.TrimSpace(os.Getenv("COMSPEC"))}
	if sysRoot := strings.TrimSpace(os.Getenv("SystemRoot")); sysRoot != "" {
		candidates = append(candidates, filepath.Join(sysRoot, "System32", "cmd.exe"))
	}
	if winDir := strings.TrimSpace(os.Getenv("WINDIR")); winDir != "" {
		candidates = append(candidates, filepath.Join(winDir, "System32", "cmd.exe"))
	}
	candidates = append(candidates, `C:\Windows\System32\cmd.exe`)
	for _, c := range candidates {
		if c == "" {
			continue
		}
		if info, err := os.Stat(c); err == nil && !info.IsDir() {
			return c
		}
	}
	return "cmd"
}

func ensurePathContainsDir(env []string, dir string) []string {
	for i, kv := range env {
		eq := strings.IndexByte(kv, '=')
		if eq <= 0 {
			continue
		}
		if !strings.EqualFold(kv[:eq], "PATH") {
			continue
		}
		val := kv[eq+1:]
		for _, part := range filepath.SplitList(val) {
			if strings.EqualFold(strings.TrimSpace(part), dir) {
				return env
			}
		}
		out := append([]string(nil), env...)
		if val == "" {
			out[i] = kv[:eq+1] + dir
		} else {
			out[i] = kv[:eq+1] + dir + string(os.PathListSeparator) + val
		}
		return out
	}
	return append(append([]string(nil), env...), "PATH="+dir)
}
