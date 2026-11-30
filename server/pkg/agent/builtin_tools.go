package agent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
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

func builtinToolDefinitions() []builtinToolDef {
	return []builtinToolDef{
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
	}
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

func executeBuiltinTool(ctx context.Context, cwd, name string, args map[string]any) string {
	switch name {
	case "read_file":
		return toolReadFile(cwd, args)
	case "write_file":
		return toolWriteFile(cwd, args)
	case "edit_file":
		return toolEditFile(cwd, args)
	case "list_dir":
		return toolListDir(cwd, args)
	case "grep_search":
		return toolGrepSearch(cwd, args)
	case "bash":
		return toolBash(ctx, cwd, args)
	default:
		return fmt.Sprintf("error: unknown tool %q", name)
	}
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

func toolBash(ctx context.Context, cwd string, args map[string]any) string {
	command := strings.TrimSpace(stringArg(args, "command"))
	if command == "" {
		return "error: command is required"
	}
	runCtx, cancel := context.WithTimeout(ctx, builtinDefaultBashTimeout)
	defer cancel()

	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.CommandContext(runCtx, "cmd", "/C", command)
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
