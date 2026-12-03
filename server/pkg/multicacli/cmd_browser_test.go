package multicacli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

func TestBrowserCLI_ForwardsToDaemonBridge(t *testing.T) {
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/browser/use" || r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Fatalf("decode body: %v", err)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"output":   `{"url":"https://example.com","title":"Example"}`,
			"is_error": false,
		})
	}))
	defer srv.Close()

	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("CODEOPC_BROWSER_ENABLED", "1")
	t.Setenv("CODEOPC_DAEMON_PORT", u.Port())
	t.Setenv("CODEOPC_BROWSER_SESSION_KEY", "sess-1")

	if code := Execute([]string{"browser", "open", "https://example.com"}); code != 0 {
		t.Fatalf("Execute(browser open) exit = %d, want 0", code)
	}
	args, _ := gotBody["args"].(map[string]any)
	if args["action"] != "open" || args["url"] != "https://example.com" {
		t.Fatalf("unexpected forwarded args: %v", args)
	}
	if gotBody["session_key"] != "sess-1" {
		t.Fatalf("session_key = %v, want sess-1", gotBody["session_key"])
	}
}

func TestBrowserCLI_FailsWhenDisabled(t *testing.T) {
	t.Setenv("CODEOPC_BROWSER_ENABLED", "")
	if code := Execute([]string{"browser", "open", "https://example.com"}); code == 0 {
		t.Fatalf("expected non-zero exit when CODEOPC_BROWSER_ENABLED is unset")
	}
}
