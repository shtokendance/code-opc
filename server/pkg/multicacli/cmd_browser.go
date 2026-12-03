package multicacli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/multica-ai/multica/server/pkg/browser"
)

var browserCmd = &cobra.Command{
	Use:   "browser <action> [url]",
	Short: "Control the built-in browser window (open, snapshot, click, type, screenshot, close)",
	Long: `Control a persistent visible browser window via the CodeOPC daemon.

Actions:
  open [url]   Open a URL (pass URL as 2nd arg or --url)
  snapshot     Capture interactive elements / DOM snapshot
  click        Click an element (--selector)
  type         Type text into an element (--selector, --text)
  select       Select an option (--selector, --value)
  scroll       Scroll the page (--direction up|down, --amount)
  wait         Wait for selector or duration (--selector or --ms)
  eval         Evaluate JavaScript (--script)
  screenshot   Take a screenshot (--full-page)
  close        Close the browser window`,
	Args: cobra.RangeArgs(1, 2),
	RunE: runBrowserCLI,
}

func init() {
	browserCmd.Flags().String("url", "", "Target URL for action=open")
	browserCmd.Flags().String("selector", "", "CSS selector for click/type/select/wait")
	browserCmd.Flags().String("text", "", "Text to type for action=type")
	browserCmd.Flags().String("value", "", "Option value for action=select")
	browserCmd.Flags().String("direction", "down", "Scroll direction (up or down)")
	browserCmd.Flags().Int("amount", 0, "Scroll amount in pixels")
	browserCmd.Flags().Int("ms", 0, "Wait duration in milliseconds")
	browserCmd.Flags().String("script", "", "JavaScript expression for action=eval")
	browserCmd.Flags().Bool("full-page", false, "Capture full page screenshot")
	browserCmd.Flags().String("json", "", "Raw JSON arguments object (overrides individual flags when provided)")
}

// runBrowserAction executes a browser action via the daemon HTTP bridge or in-process pool.
func runBrowserAction(ctx context.Context, args map[string]any) (string, bool) {
	if os.Getenv("CODEOPC_BROWSER_ENABLED") != "1" {
		return "use_browser is disabled for this agent", true
	}
	wd, _ := os.Getwd()
	if port := strings.TrimSpace(os.Getenv("CODEOPC_DAEMON_PORT")); port != "" {
		return callDaemonBrowser(ctx, port, os.Getenv("CODEOPC_BROWSER_SESSION_KEY"), wd, args)
	}
	mgr := browser.DefaultPool.Get(os.Getenv("CODEOPC_BROWSER_SESSION_KEY"))
	out, err := mgr.UseBrowser(ctx, wd, args)
	if err != nil {
		return err.Error(), true
	}
	return out, false
}

func runBrowserCLI(cmd *cobra.Command, args []string) error {
	action := strings.TrimSpace(args[0])
	payload := map[string]any{
		"action": action,
	}

	if rawJSON, _ := cmd.Flags().GetString("json"); strings.TrimSpace(rawJSON) != "" {
		if err := json.Unmarshal([]byte(rawJSON), &payload); err != nil {
			return fmt.Errorf("invalid --json payload: %w", err)
		}
		if _, ok := payload["action"]; !ok {
			payload["action"] = action
		}
	} else {
		if len(args) > 1 && strings.TrimSpace(args[1]) != "" {
			payload["url"] = strings.TrimSpace(args[1])
		}
		if v, _ := cmd.Flags().GetString("url"); strings.TrimSpace(v) != "" {
			payload["url"] = strings.TrimSpace(v)
		}
		if v, _ := cmd.Flags().GetString("selector"); strings.TrimSpace(v) != "" {
			payload["selector"] = strings.TrimSpace(v)
		}
		if v, _ := cmd.Flags().GetString("text"); v != "" {
			payload["text"] = v
		}
		if v, _ := cmd.Flags().GetString("value"); v != "" {
			payload["value"] = v
		}
		if cmd.Flags().Changed("direction") {
			v, _ := cmd.Flags().GetString("direction")
			payload["direction"] = v
		}
		if v, _ := cmd.Flags().GetInt("amount"); v > 0 {
			payload["amount"] = v
		}
		if v, _ := cmd.Flags().GetInt("ms"); v > 0 {
			payload["ms"] = v
		}
		if v, _ := cmd.Flags().GetString("script"); strings.TrimSpace(v) != "" {
			payload["script"] = v
		}
		if v, _ := cmd.Flags().GetBool("full-page"); v {
			payload["full_page"] = true
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	out, isErr := runBrowserAction(ctx, payload)
	if isErr {
		return fmt.Errorf("%s", out)
	}
	fmt.Fprintln(os.Stdout, out)
	return nil
}
