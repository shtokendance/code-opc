package browser

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/chromedp/chromedp"
)

const (
	defaultActionTimeout = 30 * time.Second
	maxTextSnapshotChars = 8000
	maxInteractiveItems  = 60
)

// DefaultHeadless controls whether browser sessions default to headless mode
// (true when an embedded desktop viewer renders screencast frames).
var DefaultHeadless = false

// Manager owns a lazy-initialized chromedp browser session.
// Safe for sequential or concurrent tool calls.
type Manager struct {
	mu            sync.Mutex
	pool          *Pool
	sessionKey    string
	allocCtx      context.Context
	allocCancel   context.CancelFunc
	ctx           context.Context
	ctxCancel     context.CancelFunc
	activeCancel  context.CancelFunc
	userDataDir   string
	headless      bool
	screencastOn  bool
	userTakenOver bool
	lastURL       string
	lastTitle     string
}

// Pool holds persistent browser Managers keyed by session key (e.g. agent ID)
// so a browser window stays open across multiple turns and tasks until the
// user explicitly asks to close it.
type Pool struct {
	mu       sync.Mutex
	sessions map[string]*Manager
	observer ViewerObserver
}

// DefaultPool is the process-wide browser session pool shared by the daemon,
// builtin agent, and local HTTP bridge.
var DefaultPool = NewPool()

// NewPool creates an empty Pool.
func NewPool() *Pool {
	return &Pool{sessions: make(map[string]*Manager)}
}

// Get returns the persistent Manager for key, creating one if needed.
func (p *Pool) Get(key string) *Manager {
	k := strings.TrimSpace(key)
	if k == "" {
		k = "default"
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if m, ok := p.sessions[k]; ok {
		return m
	}
	m := &Manager{pool: p, sessionKey: k}
	p.sessions[k] = m
	return m
}

// CloseAll closes every active browser session in the pool.
func (p *Pool) CloseAll() {
	p.mu.Lock()
	managers := make([]*Manager, 0, len(p.sessions))
	for k, m := range p.sessions {
		managers = append(managers, m)
		delete(p.sessions, k)
	}
	p.mu.Unlock()
	for _, m := range managers {
		m.Close()
	}
}

// NewManager creates an idle browser Manager. The browser process is launched
// lazily on the first `open` or interaction call.
func NewManager() *Manager {
	return &Manager{}
}

// Close tears down the active browser session if one was started.
func (m *Manager) Close() {
	m.mu.Lock()
	pool := m.pool
	key := m.sessionKey
	m.closeLocked()
	m.mu.Unlock()
	if pool != nil && key != "" {
		pool.emitState(StateEvent{SessionKey: key, Open: false})
	}
}

func (m *Manager) closeLocked() {
	if m.ctxCancel != nil {
		m.ctxCancel()
		m.ctxCancel = nil
	}
	if m.allocCancel != nil {
		m.allocCancel()
		m.allocCancel = nil
	}
	if m.userDataDir != "" {
		_ = os.RemoveAll(m.userDataDir)
		m.userDataDir = ""
	}
	m.ctx = nil
	m.allocCtx = nil
	m.activeCancel = nil
	m.screencastOn = false
	m.userTakenOver = false
	m.lastURL = ""
	m.lastTitle = ""
}

func (m *Manager) ensureSession(headless bool) (context.Context, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.ctx != nil && m.ctx.Err() == nil {
		return m.ctx, nil
	}
	m.closeLocked()

	exePath := findBrowserExecutable()
	if exePath == "" {
		return nil, fmt.Errorf("no Chrome, Edge, or Chromium browser executable found on this machine")
	}

	userDataDir, err := os.MkdirTemp("", "codeopc-browser-*")
	if err != nil {
		return nil, fmt.Errorf("create browser profile dir: %w", err)
	}

	opts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.ExecPath(exePath),
		chromedp.UserDataDir(userDataDir),
		chromedp.Flag("headless", headless),
		chromedp.Flag("disable-blink-features", "AutomationControlled"),
		chromedp.Flag("no-first-run", true),
		chromedp.Flag("no-default-browser-check", true),
		chromedp.WindowSize(1280, 860),
	)
	if !headless {
		// Ensure visible window is not suppressed by DefaultExecAllocatorOptions.
		opts = append(opts, chromedp.Flag("disable-gpu", false))
	}

	allocCtx, allocCancel := chromedp.NewExecAllocator(context.Background(), opts...)
	ctx, ctxCancel := chromedp.NewContext(allocCtx)
	if _, err := chromedp.Run(ctx, chromedp.Title()); err != nil {
		ctxCancel()
		allocCancel()
		_ = os.RemoveAll(userDataDir)
		return nil, fmt.Errorf("launch browser (%s): %w", exePath, err)
	}

	m.allocCtx = allocCtx
	m.allocCancel = allocCancel
	m.ctx = ctx
	m.ctxCancel = ctxCancel
	m.userDataDir = userDataDir
	m.headless = headless
	return m.ctx, nil
}

// UseBrowser executes a single browser action and returns a structured text or
// JSON result suitable for LLM tool output.
func (m *Manager) UseBrowser(ctx context.Context, workDir string, args map[string]any) (string, error) {
	action := strings.ToLower(strings.TrimSpace(strArg(args, "action")))
	if action == "" {
		return "", fmt.Errorf("action is required (open, snapshot, click, type, select, scroll, wait, eval, screenshot, close)")
	}

	if action == "close" {
		m.Close()
		return "Browser session closed.", nil
	}

	m.mu.Lock()
	takenOver := m.userTakenOver
	m.mu.Unlock()
	if takenOver {
		return "", fmt.Errorf("browser is currently paused for manual user control; wait for the user to resume agent control")
	}

	headless := boolArg(args, "headless", DefaultHeadless)
	bctx, err := m.ensureSession(headless)
	if err != nil {
		return "", err
	}
	m.attachScreencast(bctx)
	if m.pool != nil {
		m.pool.emitState(m.snapshotState(true, summarizeBrowserAction(action, args)))
	}

	timeout := defaultActionTimeout
	if ms := intArg(args, "timeout_ms", 0); ms > 0 {
		timeout = time.Duration(ms) * time.Millisecond
		if timeout > 2*time.Minute {
			timeout = 2 * time.Minute
		}
	}
	runCtx, cancel := context.WithTimeout(bctx, timeout)
	m.mu.Lock()
	m.activeCancel = cancel
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		m.activeCancel = nil
		m.mu.Unlock()
		cancel()
	}()

	// Cancel runCtx if caller context is cancelled.
	stopWatch := context.AfterFunc(ctx, cancel)
	defer stopWatch()

	defer func() {
		if m.pool != nil {
			m.refreshMeta(bctx)
			m.pool.emitState(m.snapshotState(false, ""))
		}
	}()

	switch action {
	case "open":
		rawURL := strings.TrimSpace(strArg(args, "url"))
		if rawURL == "" {
			return "", fmt.Errorf("url is required for action=open")
		}
		if !strings.Contains(rawURL, "://") {
			rawURL = "https://" + rawURL
		}
		if err := chromedp.Do(runCtx,
			chromedp.Navigate(rawURL),
			chromedp.WaitReady("body"),
		); err != nil {
			return "", fmt.Errorf("navigate to %q: %w", rawURL, err)
		}
		return captureSnapshot(runCtx)

	case "snapshot":
		return captureSnapshot(runCtx)

	case "click":
		sel, err := resolveTargetSelector(args)
		if err != nil {
			return "", err
		}
		if err := chromedp.Do(runCtx,
			chromedp.WaitVisible(sel),
			chromedp.Click(sel),
		); err != nil {
			return "", fmt.Errorf("click %q: %w", sel, err)
		}
		return captureSnapshot(runCtx)

	case "type":
		sel, err := resolveTargetSelector(args)
		if err != nil {
			return "", err
		}
		text := strArg(args, "text")
		actions := []chromedp.Action[chromedp.Void]{
			chromedp.WaitVisible(sel),
		}
		if boolArg(args, "clear", true) {
			actions = append(actions, chromedp.Clear(sel))
		}
		actions = append(actions, chromedp.SendKeys(sel, text))
		if boolArg(args, "submit", false) {
			actions = append(actions, chromedp.SendKeys(sel, "\r"))
		}
		if err := chromedp.Do(runCtx, actions...); err != nil {
			return "", fmt.Errorf("type into %q: %w", sel, err)
		}
		return captureSnapshot(runCtx)

	case "select":
		sel, err := resolveTargetSelector(args)
		if err != nil {
			return "", err
		}
		val := strArg(args, "value")
		if err := chromedp.Do(runCtx,
			chromedp.WaitVisible(sel),
			chromedp.SetValue(sel, val),
		); err != nil {
			return "", fmt.Errorf("select %q on %q: %w", val, sel, err)
		}
		return captureSnapshot(runCtx)

	case "scroll":
		dir := strings.ToLower(strings.TrimSpace(strArg(args, "direction")))
		pixels := intArg(args, "pixels", 600)
		var js string
		switch dir {
		case "up":
			js = fmt.Sprintf("window.scrollBy(0, -%d)", pixels)
		case "top":
			js = "window.scrollTo(0, 0)"
		case "bottom":
			js = "window.scrollTo(0, document.body.scrollHeight)"
		default:
			js = fmt.Sprintf("window.scrollBy(0, %d)", pixels)
		}
		if _, err := chromedp.Run(runCtx, chromedp.Evaluate[chromedp.Void](js)); err != nil {
			return "", fmt.Errorf("scroll: %w", err)
		}
		return captureSnapshot(runCtx)

	case "wait":
		if sel := strings.TrimSpace(strArg(args, "selector")); sel != "" {
			if _, err := chromedp.Run(runCtx, chromedp.WaitVisible(sel)); err != nil {
				return "", fmt.Errorf("wait for %q: %w", sel, err)
			}
			return captureSnapshot(runCtx)
		}
		ms := intArg(args, "ms", 1000)
		if ms < 0 {
			ms = 0
		}
		if ms > 30000 {
			ms = 30000
		}
		select {
		case <-time.After(time.Duration(ms) * time.Millisecond):
			return captureSnapshot(runCtx)
		case <-runCtx.Done():
			return "", runCtx.Err()
		}

	case "eval":
		script := strings.TrimSpace(strArg(args, "script"))
		if script == "" {
			return "", fmt.Errorf("script is required for action=eval")
		}
		res, err := chromedp.Run(runCtx, chromedp.Evaluate[any](script))
		if err != nil {
			return "", fmt.Errorf("eval: %w", err)
		}
		encoded, err := json.MarshalIndent(res, "", "  ")
		if err != nil {
			return fmt.Sprintf("%v", res), nil
		}
		return string(encoded), nil

	case "screenshot":
		var buf []byte
		if boolArg(args, "full_page", false) {
			buf, err = chromedp.Run(runCtx, chromedp.FullScreenshot(90))
			if err != nil {
				return "", fmt.Errorf("full screenshot: %w", err)
			}
		} else {
			buf, err = chromedp.Run(runCtx, chromedp.CaptureScreenshot())
			if err != nil {
				return "", fmt.Errorf("screenshot: %w", err)
			}
		}
		dir := strings.TrimSpace(workDir)
		if dir == "" {
			dir = os.TempDir()
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return "", fmt.Errorf("prepare screenshot dir: %w", err)
		}
		outPath := filepath.Join(dir, fmt.Sprintf("browser_screenshot_%d.png", time.Now().UnixMilli()))
		if err := os.WriteFile(outPath, buf, 0o644); err != nil {
			return "", fmt.Errorf("write screenshot: %w", err)
		}
		return fmt.Sprintf("Screenshot saved to: %s (%d bytes)", outPath, len(buf)), nil

	default:
		return "", fmt.Errorf("unsupported browser action %q", action)
	}
}

func resolveTargetSelector(args map[string]any) (string, error) {
	if sel := strings.TrimSpace(strArg(args, "selector")); sel != "" {
		return sel, nil
	}
	if rawRef, ok := args["ref"]; ok && rawRef != nil {
		refIdx := -1
		switch v := rawRef.(type) {
		case float64:
			refIdx = int(v)
		case int:
			refIdx = v
		case string:
			if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
				refIdx = n
			}
		}
		if refIdx >= 0 {
			return fmt.Sprintf(`[data-codeopc-ref="%d"]`, refIdx), nil
		}
	}
	return "", fmt.Errorf("selector or ref is required")
}

type snapshotPayload struct {
	URL         string   `json:"url"`
	Title       string   `json:"title"`
	Text        string   `json:"text"`
	Interactive []string `json:"interactive"`
}

func captureSnapshot(ctx context.Context) (string, error) {
	script := fmt.Sprintf(`(() => {
		const maxText = %d;
		const maxItems = %d;
		const els = Array.from(document.querySelectorAll('a[href],button,input,textarea,select,[role="button"],[role="link"],[role="textbox"]'));
		const items = [];
		let idx = 0;
		for (const el of els) {
			if (items.length >= maxItems) break;
			const rect = el.getBoundingClientRect();
			if (rect.width <= 0 && rect.height <= 0) continue;
			el.setAttribute('data-codeopc-ref', String(idx));
			const tag = el.tagName.toLowerCase();
			const type = el.getAttribute('type') || '';
			const label = (el.innerText || el.getAttribute('aria-label') || el.getAttribute('placeholder') || el.getAttribute('name') || el.value || '').replace(/\s+/g, ' ').trim().slice(0, 80);
			const href = tag === 'a' ? (el.getAttribute('href') || '').slice(0, 80) : '';
			let desc = '[' + idx + '] <' + tag + (type ? ' type="' + type + '"' : '') + '>';
			if (label) desc += ' ' + JSON.stringify(label);
			if (href) desc += ' -> ' + href;
			items.push(desc);
			idx++;
		}
		const bodyText = (document.body ? document.body.innerText : '').replace(/\n{3,}/g, '\n\n').trim().slice(0, maxText);
		return {
			url: location.href,
			title: document.title || '',
			text: bodyText,
			interactive: items
		};
	})()`, maxTextSnapshotChars, maxInteractiveItems)

	snap, err := chromedp.Run(ctx, chromedp.Evaluate[snapshotPayload](script))
	if err != nil {
		return "", fmt.Errorf("capture snapshot: %w", err)
	}

	var b strings.Builder
	fmt.Fprintf(&b, "URL: %s\nTitle: %s\n", snap.URL, snap.Title)
	if len(snap.Interactive) > 0 {
		b.WriteString("\nInteractive elements (use ref index or CSS selector):\n")
		for _, item := range snap.Interactive {
			b.WriteString(item)
			b.WriteByte('\n')
		}
	}
	if snap.Text != "" {
		b.WriteString("\nPage text:\n")
		b.WriteString(snap.Text)
	}
	return b.String(), nil
}

func findBrowserExecutable() string {
	if envPath := strings.TrimSpace(os.Getenv("CODEOPC_BROWSER_PATH")); envPath != "" {
		if info, err := os.Stat(envPath); err == nil && !info.IsDir() {
			return envPath
		}
	}

	var candidates []string
	switch runtime.GOOS {
	case "darwin":
		candidates = []string{
			"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
			"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
			"/Applications/Chromium.app/Contents/MacOS/Chromium",
			"/Applications/Brave Browser.app/Contents/MacOS/Brave Browser",
		}
	case "windows":
		for _, root := range []string{
			os.Getenv("ProgramFiles"),
			os.Getenv("ProgramFiles(x86)"),
			os.Getenv("LocalAppData"),
		} {
			if root == "" {
				continue
			}
			candidates = append(candidates,
				filepath.Join(root, "Google", "Chrome", "Application", "chrome.exe"),
				filepath.Join(root, "Microsoft", "Edge", "Application", "msedge.exe"),
				filepath.Join(root, "Chromium", "Application", "chrome.exe"),
			)
		}
	default:
		candidates = []string{
			"google-chrome",
			"google-chrome-stable",
			"chromium",
			"chromium-browser",
			"microsoft-edge",
		}
	}

	for _, c := range candidates {
		if c == "" {
			continue
		}
		if filepath.IsAbs(c) {
			if info, err := os.Stat(c); err == nil && !info.IsDir() {
				return c
			}
		} else if p, err := exec.LookPath(c); err == nil {
			return p
		}
	}

	for _, name := range []string{"google-chrome", "chrome", "chromium", "msedge"} {
		if p, err := exec.LookPath(name); err == nil {
			return p
		}
	}
	return ""
}

func strArg(args map[string]any, key string) string {
	v, ok := args[key]
	if !ok || v == nil {
		return ""
	}
	s, ok := v.(string)
	if ok {
		return s
	}
	return fmt.Sprintf("%v", v)
}

func boolArg(args map[string]any, key string, def bool) bool {
	v, ok := args[key]
	if !ok || v == nil {
		return def
	}
	b, ok := v.(bool)
	if ok {
		return b
	}
	return def
}

func intArg(args map[string]any, key string, def int) int {
	v, ok := args[key]
	if !ok || v == nil {
		return def
	}
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case string:
		if parsed, err := strconv.Atoi(strings.TrimSpace(n)); err == nil {
			return parsed
		}
	}
	return def
}
