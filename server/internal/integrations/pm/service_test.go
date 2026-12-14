package pm

import (
	"regexp"
	"testing"
)

func TestExtractScheduleDatesMapsScheduleAndFallbacks(t *testing.T) {
	delta := CanonicalWorkItemDelta{
		RemoteFields: map[string]any{
			// 2026-12-07 00:00:00 +08 -> 2026-12-10 23:59:59.999 +08
			"schedule":    map[string]any{"start_time": float64(1796572800000), "end_time": float64(1796918399999)},
			"start_time":  float64(1796128430714),
			"finish_time": nil,
		},
	}
	start, due, created := extractScheduleDates(delta)
	if !start.Valid || start.Time.Format("2006-01-02") != "2026-12-07" {
		t.Fatalf("start = %+v, want 2026-12-07", start)
	}
	if !due.Valid || due.Time.Format("2006-01-02") != "2026-12-10" {
		t.Fatalf("due = %+v, want 2026-12-10", due)
	}
	if created == nil || created.UnixMilli() != 1796128430714 {
		t.Fatalf("created = %v, want 1796128430714", created)
	}

	// Fallback when schedule is absent: use system start_time / finish_time.
	fallback := CanonicalWorkItemDelta{
		RemoteFields: map[string]any{
			"start_time":  float64(1796017281056),
			"finish_time": float64(1796205659782),
		},
	}
	s2, d2, c2 := extractScheduleDates(fallback)
	if !s2.Valid || !d2.Valid || c2 == nil {
		t.Fatalf("expected fallback dates to be populated, got %v %v %v", s2, d2, c2)
	}
}

func TestInferStatusCategory(t *testing.T) {
	cases := []struct {
		name string
		want string
	}{
		{"测试完成", "started"},
		{"提测", "started"},
		{"Merge完成", "started"},
		{"待发布", "started"},
		{"开发", "started"},
		{"已完成", "done"},
		{"已上线", "done"},
		{"已关闭", "closed"},
		{"已终止", "closed"},
		{"已拒绝", "closed"},
		{"新建", "unstarted"},
		{"未开始", "unstarted"},
		{"未完成", "unstarted"},
	}
	for _, tc := range cases {
		if got := inferStatusCategory(tc.name); got != tc.want {
			t.Errorf("inferStatusCategory(%q) = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestResolveStatusColor(t *testing.T) {
	hexRe := regexp.MustCompile(`^#[0-9a-f]{6}$`)
	cases := []struct {
		remote   string
		category string
		want     string
	}{
		{"green-1", "done", "#22c55e"},
		{"light-blue-1", "started", "#3b82f6"},
		{"violet-1", "started", "#8b5cf6"},
		{"amber-1", "started", "#f59e0b"},
		{"red-1", "started", "#ef4444"},
		{"grey-1", "unstarted", "#6b7280"},
		{"", "done", "#22c55e"},
		{"", "started", "#f59e0b"},
		{"", "unstarted", "#6b7280"},
	}
	for _, tc := range cases {
		got := resolveStatusColor(tc.remote, tc.category)
		if !hexRe.MatchString(got) {
			t.Fatalf("resolveStatusColor(%q, %q) = %q does not match #rrggbb", tc.remote, tc.category, got)
		}
		if got != tc.want {
			t.Errorf("resolveStatusColor(%q, %q) = %q, want %q", tc.remote, tc.category, got, tc.want)
		}
	}
}

func TestPopulateDefaultOutboundMappings_MergesMissingWithoutOverwriting(t *testing.T) {
	m := map[string]TypeStatusMapping{
		"issue": {
			Inbound: map[string]string{
				"OPEN":        "todo",
				"IN PROGRESS": "fs_123",
				"RESOLVED":    "fs_456",
				"CLOSED":      "cancelled",
			},
			Outbound: map[string]string{
				"todo":      "OPEN",
				"cancelled": "__none__",
			},
		},
	}
	if !populateDefaultOutboundMappings(m) {
		t.Fatal("expected populateDefaultOutboundMappings to report changes")
	}
	out := m["issue"].Outbound
	if out["todo"] != "OPEN" || out["cancelled"] != "__none__" {
		t.Fatalf("existing outbound mappings should be preserved: %+v", out)
	}
	if out["fs_123"] != "IN PROGRESS" || out["fs_456"] != "RESOLVED" {
		t.Fatalf("missing outbound mappings were not merged: %+v", out)
	}
	if populateDefaultOutboundMappings(m) {
		t.Fatal("second pass should report no changes")
	}
}

func TestHasMissingStatusMapping(t *testing.T) {
	if !hasMissingStatusMapping([]string{"story", "issue"}, nil) {
		t.Fatal("nil map should be treated as missing")
	}
	if !hasMissingStatusMapping([]string{"story", "issue"}, map[string]TypeStatusMapping{
		"story": {Inbound: map[string]string{"started": "fs_1"}},
	}) {
		t.Fatal("missing issue mapping should return true")
	}
	if hasMissingStatusMapping([]string{"story", "issue"}, map[string]TypeStatusMapping{
		"story": {Inbound: map[string]string{"started": "fs_1"}},
		"issue": {Inbound: map[string]string{"OPEN": "fs_2"}},
	}) {
		t.Fatal("all mapped types should return false")
	}
}

func TestContainsTypeKey(t *testing.T) {
	if !containsTypeKey([]string{"story", "SUB_TASK"}, "sub_task") {
		t.Fatal("expected case-insensitive type key match")
	}
	if containsTypeKey([]string{"story", "issue"}, "sub_task") {
		t.Fatal("did not expect sub_task match")
	}
}

func TestWebhookURL(t *testing.T) {
	svcWithBase := NewService(nil, nil, nil, "https://example.com/")
	if got, want := svcWithBase.webhookURL("feishu_project", "conn-1"), "https://example.com/api/webhooks/pm/feishu_project/conn-1"; got != want {
		t.Fatalf("webhookURL with base = %q, want %q", got, want)
	}

	svcEmpty := NewService(nil, nil, nil, "  ")
	if got, want := svcEmpty.webhookURL("feishu_project", "conn-1"), "/api/webhooks/pm/feishu_project/conn-1"; got != want {
		t.Fatalf("webhookURL without base = %q, want %q", got, want)
	}
}
