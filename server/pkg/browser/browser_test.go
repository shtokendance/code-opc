package browser

import (
	"context"
	"strings"
	"testing"
)

func TestResolveTargetSelector(t *testing.T) {
	if sel, err := resolveTargetSelector(map[string]any{"selector": "#login-btn"}); err != nil || sel != "#login-btn" {
		t.Fatalf("selector = (%q, %v), want (#login-btn, nil)", sel, err)
	}
	if sel, err := resolveTargetSelector(map[string]any{"ref": float64(3)}); err != nil || sel != `[data-codeopc-ref="3"]` {
		t.Fatalf("ref float64 = (%q, %v)", sel, err)
	}
	if sel, err := resolveTargetSelector(map[string]any{"ref": "12"}); err != nil || sel != `[data-codeopc-ref="12"]` {
		t.Fatalf("ref string = (%q, %v)", sel, err)
	}
	if _, err := resolveTargetSelector(map[string]any{}); err == nil {
		t.Fatal("expected error when neither selector nor ref is given")
	}
}

func TestUseBrowser_ValidationAndClose(t *testing.T) {
	m := NewManager()
	defer m.Close()

	if _, err := m.UseBrowser(context.Background(), t.TempDir(), map[string]any{}); err == nil {
		t.Fatal("expected error when action is missing")
	}
	out, err := m.UseBrowser(context.Background(), t.TempDir(), map[string]any{"action": "close"})
	if err != nil {
		t.Fatalf("close failed: %v", err)
	}
	if !strings.Contains(out, "closed") {
		t.Fatalf("unexpected close output: %q", out)
	}
}

func TestPool_ReusesManagerBySessionKey(t *testing.T) {
	p := NewPool()
	defer p.CloseAll()

	m1 := p.Get("agent-1")
	m2 := p.Get("agent-1")
	m3 := p.Get("agent-2")
	if m1 != m2 {
		t.Fatal("expected same Manager instance for same session key")
	}
	if m1 == m3 {
		t.Fatal("expected different Manager instances for different session keys")
	}
}
