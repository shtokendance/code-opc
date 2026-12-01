package approval

import (
	"context"
	"testing"
)

func TestBrokerRememberForTaskAndDenyWithoutPrompter(t *testing.T) {
	b := NewBroker()

	// Without prompter: fail closed.
	dec, err := b.Request(context.Background(), Request{
		TaskID: "t1",
		Tool:   "bash",
	})
	if err == nil || dec.Allowed {
		t.Fatalf("expected error + denied without prompter, got dec=%+v err=%v", dec, err)
	}

	calls := 0
	b.SetPrompter(PrompterFunc(func(_ context.Context, req Request) (Decision, error) {
		calls++
		return Decision{Allowed: true, RememberForTask: true}, nil
	}))

	dec, err = b.Request(context.Background(), Request{
		TaskID: "t1",
		Tool:   "bash",
	})
	if err != nil || !dec.Allowed {
		t.Fatalf("first request failed: dec=%+v err=%v", dec, err)
	}

	// Second call for same task+tool should hit remembered cache.
	dec, err = b.Request(context.Background(), Request{
		TaskID: "t1",
		Tool:   "bash",
	})
	if err != nil || !dec.Allowed || calls != 1 {
		t.Fatalf("expected remembered grant without second prompt, got calls=%d dec=%+v err=%v", calls, dec, err)
	}

	b.ClearTask("t1")
	dec, err = b.Request(context.Background(), Request{
		TaskID: "t1",
		Tool:   "bash",
	})
	if err != nil || !dec.Allowed || calls != 2 {
		t.Fatalf("expected prompt after ClearTask, got calls=%d dec=%+v err=%v", calls, dec, err)
	}
}

func TestIsDangerousTool(t *testing.T) {
	if !IsDangerousTool("bash", nil) {
		t.Fatal("bash must be dangerous")
	}
	if !IsDangerousTool("write_file", nil) {
		t.Fatal("write_file must be dangerous")
	}
	if !IsDangerousTool("use_browser", map[string]any{"action": "open"}) {
		t.Fatal("use_browser open must be dangerous")
	}
	if IsDangerousTool("use_browser", map[string]any{"action": "snapshot"}) {
		t.Fatal("use_browser snapshot should be safe")
	}
	if IsDangerousTool("read_file", nil) {
		t.Fatal("read_file should be safe")
	}
}
