package browser

import (
	"context"
	"encoding/base64"
	"fmt"
	"strings"
	"time"

	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
)

// FrameEvent carries a JPEG screencast frame from a managed browser session.
type FrameEvent struct {
	SessionKey string `json:"session_key"`
	DataURL    string `json:"data_url"`
	Width      int64  `json:"width"`
	Height     int64  `json:"height"`
}

// StateEvent describes the current navigation/control state of a browser session.
type StateEvent struct {
	SessionKey         string `json:"session_key"`
	Open               bool   `json:"open"`
	URL                string `json:"url"`
	Title              string `json:"title"`
	ActiveAction       string `json:"active_action,omitempty"`
	IsAgentControlling bool   `json:"is_agent_controlling"`
	UserTakenOver      bool   `json:"user_taken_over"`
}

// ViewerObserver receives real-time frame and state updates for embedded browser UIs.
type ViewerObserver interface {
	OnBrowserFrame(FrameEvent)
	OnBrowserState(StateEvent)
}

func (p *Pool) SetObserver(obs ViewerObserver) {
	p.mu.Lock()
	p.observer = obs
	p.mu.Unlock()
	DefaultHeadless = obs != nil
}

func (p *Pool) getObserver() ViewerObserver {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.observer
}

func (p *Pool) emitFrame(ev FrameEvent) {
	if obs := p.getObserver(); obs != nil {
		obs.OnBrowserFrame(ev)
	}
}

func (p *Pool) emitState(ev StateEvent) {
	if obs := p.getObserver(); obs != nil {
		obs.OnBrowserState(ev)
	}
}

func (m *Manager) attachScreencast(bctx context.Context) {
	if m.pool == nil || m.pool.getObserver() == nil {
		return
	}
	m.mu.Lock()
	if m.screencastOn {
		m.mu.Unlock()
		return
	}
	m.screencastOn = true
	sessionKey := m.sessionKey
	pool := m.pool
	m.mu.Unlock()

	go func() {
		_ = chromedp.Listen(bctx, func(ev any) {
			switch e := ev.(type) {
			case *page.EventScreencastFrame:
				sid := e.SessionID
				var w, h int64
				if e.Metadata != nil {
					w = int64(e.Metadata.DeviceWidth)
					h = int64(e.Metadata.DeviceHeight)
				}
				raw := e.Data
				go func() {
					_, _ = chromedp.Call(bctx, page.ScreencastFrameAck, page.ScreencastFrameAckParams{SessionID: sid})
					pool.emitFrame(FrameEvent{
						SessionKey: sessionKey,
						DataURL:    "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(raw),
						Width:      w,
						Height:     h,
					})
				}()
			case *page.EventFrameNavigated:
				if e.Frame != nil && e.Frame.ParentID == "" {
					m.mu.Lock()
					m.lastURL = e.Frame.URL
					m.mu.Unlock()
					pool.emitState(m.snapshotState(false, ""))
				}
			}
		})
	}()

	q := int64(72)
	_, _ = chromedp.Call(bctx, page.Enable, page.EnableParams{})
	_, _ = chromedp.Call(bctx, page.StartScreencast, page.StartScreencastParams{
		Format:        "jpeg",
		Quality:       &q,
		MaxWidth:      1280,
		MaxHeight:     860,
		EveryNthFrame: 1,
	})
}

func (m *Manager) snapshotState(controlling bool, activeAction string) StateEvent {
	m.mu.Lock()
	key := m.sessionKey
	u := m.lastURL
	t := m.lastTitle
	takenOver := m.userTakenOver
	open := m.ctx != nil && m.ctx.Err() == nil
	m.mu.Unlock()
	return StateEvent{
		SessionKey:         key,
		Open:               open,
		URL:                u,
		Title:              t,
		ActiveAction:       activeAction,
		IsAgentControlling: controlling,
		UserTakenOver:      takenOver,
	}
}

func (m *Manager) refreshMeta(bctx context.Context) {
	u, _ := chromedp.Run(bctx, chromedp.Location())
	title, _ := chromedp.Run(bctx, chromedp.Title())
	m.mu.Lock()
	if u != "" {
		m.lastURL = u
	}
	if title != "" {
		m.lastTitle = title
	}
	m.mu.Unlock()
}

func summarizeBrowserAction(action string, args map[string]any) string {
	switch action {
	case "open":
		if u := strings.TrimSpace(strArg(args, "url")); u != "" {
			return "打开 " + u
		}
		return "打开网页"
	case "click":
		return "点击页面元素"
	case "type":
		return "输入文本"
	case "select":
		return "选择下拉项"
	case "scroll":
		return "滚动页面"
	case "snapshot":
		return "读取页面内容"
	case "wait":
		return "等待页面加载"
	case "eval":
		return "执行页面脚本"
	case "screenshot":
		return "截取页面画面"
	default:
		return action
	}
}

// Navigate opens a URL in an existing or lazy-started browser session.
func (p *Pool) Navigate(sessionKey, rawURL string) error {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return fmt.Errorf("url is required")
	}
	if !strings.Contains(rawURL, "://") {
		rawURL = "https://" + rawURL
	}
	m := p.Get(sessionKey)
	bctx, err := m.ensureSession(DefaultHeadless)
	if err != nil {
		return err
	}
	m.attachScreencast(bctx)
	runCtx, cancel := context.WithTimeout(bctx, 30*time.Second)
	defer cancel()
	if err := chromedp.Do(runCtx, chromedp.Navigate(rawURL), chromedp.WaitReady("body")); err != nil {
		return err
	}
	m.refreshMeta(runCtx)
	p.emitState(m.snapshotState(false, ""))
	return nil
}

// HistoryAction executes back, forward, or reload on a browser session.
func (p *Pool) HistoryAction(sessionKey, op string) error {
	m := p.Get(sessionKey)
	bctx, err := m.ensureSession(DefaultHeadless)
	if err != nil {
		return err
	}
	m.attachScreencast(bctx)
	runCtx, cancel := context.WithTimeout(bctx, 15*time.Second)
	defer cancel()
	switch op {
	case "back":
		err = chromedp.Do(runCtx, chromedp.NavigateBack())
	case "forward":
		err = chromedp.Do(runCtx, chromedp.NavigateForward())
	case "reload":
		err = chromedp.Do(runCtx, chromedp.Reload())
	default:
		return fmt.Errorf("unsupported history action: %s", op)
	}
	if err != nil {
		return err
	}
	m.refreshMeta(runCtx)
	p.emitState(m.snapshotState(false, ""))
	return nil
}

// DispatchMouse forwards a mouse or wheel event from the desktop viewer to CDP.
func (p *Pool) DispatchMouse(sessionKey, typ, button string, x, y, deltaX, deltaY float64, clickCount int64) error {
	m := p.Get(sessionKey)
	m.mu.Lock()
	bctx := m.ctx
	m.mu.Unlock()
	if bctx == nil || bctx.Err() != nil {
		return nil
	}
	var evType input.DispatchMouseEventType
	switch typ {
	case "mousePressed":
		evType = input.DispatchMouseEventTypeMousePressed
	case "mouseReleased":
		evType = input.DispatchMouseEventTypeMouseReleased
	case "mouseMoved":
		evType = input.DispatchMouseEventTypeMouseMoved
	case "mouseWheel":
		evType = input.DispatchMouseEventTypeMouseWheel
	default:
		return fmt.Errorf("unknown mouse event type: %s", typ)
	}
	btn := input.MouseButton("none")
	switch button {
	case "left":
		btn = input.MouseButton("left")
	case "right":
		btn = input.MouseButton("right")
	case "middle":
		btn = input.MouseButton("middle")
	}
	params := input.DispatchMouseEventParams{
		Type:       evType,
		X:          x,
		Y:          y,
		Button:     btn,
		ClickCount: clickCount,
	}
	if evType == input.DispatchMouseEventTypeMouseWheel {
		params.DeltaX = deltaX
		params.DeltaY = deltaY
	}
	_, err := chromedp.Call(bctx, input.DispatchMouseEvent, params)
	return err
}

// DispatchKey forwards a keyboard event from the desktop viewer to CDP.
func (p *Pool) DispatchKey(sessionKey, typ, key, code, text string, modifiers int64) error {
	m := p.Get(sessionKey)
	m.mu.Lock()
	bctx := m.ctx
	m.mu.Unlock()
	if bctx == nil || bctx.Err() != nil {
		return nil
	}
	var evType input.DispatchKeyEventType
	switch typ {
	case "keyDown":
		evType = input.DispatchKeyEventTypeKeyDown
	case "keyUp":
		evType = input.DispatchKeyEventTypeKeyUp
	case "char":
		evType = input.DispatchKeyEventTypeChar
	default:
		return fmt.Errorf("unknown key event type: %s", typ)
	}
	params := input.DispatchKeyEventParams{
		Type:      evType,
		Key:       key,
		Code:      code,
		Modifiers: modifiers,
	}
	if text != "" {
		params.Text = text
		params.UnmodifiedText = text
	}
	_, err := chromedp.Call(bctx, input.DispatchKeyEvent, params)
	return err
}

// InsertText commits composed text (e.g. IME input) into the active element.
func (p *Pool) InsertText(sessionKey, text string) error {
	if text == "" {
		return nil
	}
	m := p.Get(sessionKey)
	m.mu.Lock()
	bctx := m.ctx
	m.mu.Unlock()
	if bctx == nil || bctx.Err() != nil {
		return nil
	}
	_, err := chromedp.Call(bctx, input.InsertText, input.InsertTextParams{Text: text})
	return err
}

// StopControl cancels any in-flight agent browser action and marks the session
// as manually taken over by the user.
func (p *Pool) StopControl(sessionKey string) {
	m := p.Get(sessionKey)
	m.mu.Lock()
	m.userTakenOver = true
	cancel := m.activeCancel
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	p.emitState(m.snapshotState(false, ""))
}

// ResumeControl releases manual user takeover so the agent may drive the
// browser session again.
func (p *Pool) ResumeControl(sessionKey string) {
	m := p.Get(sessionKey)
	m.mu.Lock()
	m.userTakenOver = false
	m.mu.Unlock()
	p.emitState(m.snapshotState(false, ""))
}

// CloseSession tears down the specified session and notifies the UI.
func (p *Pool) CloseSession(sessionKey string) {
	k := strings.TrimSpace(sessionKey)
	if k == "" {
		k = "default"
	}
	p.mu.Lock()
	m, ok := p.sessions[k]
	if ok {
		delete(p.sessions, k)
	}
	p.mu.Unlock()
	if m != nil {
		m.Close()
	}
	p.emitState(StateEvent{SessionKey: k, Open: false})
}
