package pm

import (
	"testing"

	"github.com/google/uuid"
)

func TestCanonicalWorkItemTypeName(t *testing.T) {
	cases := []struct {
		externalType string
		remoteName   string
		want         string
	}{
		{externalType: "story", remoteName: "", want: "需求"},
		{externalType: "ISSUE", remoteName: "", want: "缺陷"},
		{externalType: "sub_task", remoteName: " ", want: "任务"},
		{externalType: "sprint", remoteName: "", want: "迭代"},
		{externalType: "story", remoteName: " 特性需求 ", want: "特性需求"},
		{externalType: "custom_type", remoteName: "", want: "custom_type"},
	}
	for _, tc := range cases {
		if got := canonicalWorkItemTypeName(tc.externalType, tc.remoteName); got != tc.want {
			t.Fatalf("canonicalWorkItemTypeName(%q, %q) = %q, want %q", tc.externalType, tc.remoteName, got, tc.want)
		}
	}
}

func TestMergeWorkItemTypeOptions_ValidUUIDsColorsAndIdempotent(t *testing.T) {
	specs := defaultWorkItemTypeSpecs()
	merged, changed := mergeWorkItemTypeOptions(nil, specs)
	if !changed {
		t.Fatal("expected initial merge to report changed=true")
	}
	if len(merged) != 3 {
		t.Fatalf("len(merged) = %d, want 3", len(merged))
	}
	for _, opt := range merged {
		if _, err := uuid.Parse(opt.ID); err != nil {
			t.Fatalf("option %q has invalid UUID %q: %v", opt.Name, opt.ID, err)
		}
		if len(opt.Color) != 7 || opt.Color[0] != '#' {
			t.Fatalf("option %q has invalid color %q", opt.Name, opt.Color)
		}
	}

	// Re-merging with same specs or case/whitespace variants should be idempotent.
	second, changed2 := mergeWorkItemTypeOptions(merged, []workItemTypeSpec{
		{Key: "story", Name: " 需求 "},
		{Key: "issue", Name: "缺陷"},
		{Key: "sub_task", Name: "任务"},
	})
	if changed2 {
		t.Fatal("expected idempotent merge to report changed=false")
	}
	if len(second) != 3 {
		t.Fatalf("len(second) = %d, want 3", len(second))
	}

	// Adding a custom type preserves existing IDs and appends the new option with valid UUID.
	custom, changed3 := mergeWorkItemTypeOptions(second, []workItemTypeSpec{
		{Key: "Task", Name: "Task"},
		{Key: "story", Name: "需求"},
	})
	if !changed3 {
		t.Fatal("expected adding custom type to report changed=true")
	}
	if len(custom) != 4 {
		t.Fatalf("len(custom) = %d, want 4", len(custom))
	}
	if custom[0].ID != merged[0].ID || custom[3].Name != "Task" {
		t.Fatalf("unexpected custom options order/IDs: %+v", custom)
	}
	if _, err := uuid.Parse(custom[3].ID); err != nil {
		t.Fatalf("custom option has invalid UUID %q: %v", custom[3].ID, err)
	}
	// Duplicate with different casing should not add another option.
	dup, changed4 := mergeWorkItemTypeOptions(custom, []workItemTypeSpec{
		{Key: "task", Name: "task"},
	})
	if changed4 || len(dup) != 4 {
		t.Fatalf("expected case-insensitive dedupe, changed=%v len=%d", changed4, len(dup))
	}
}

func TestFindWorkItemTypeOptionID(t *testing.T) {
	options := []workItemTypeOption{
		{ID: "01950000-0000-7000-8000-000000000001", Name: "需求", Color: "#2563eb"},
		{ID: "01950000-0000-7000-8000-000000000002", Name: "Task", Color: "#64748b"},
	}
	if got := findWorkItemTypeOptionID(options, " 需求 "); got != "01950000-0000-7000-8000-000000000001" {
		t.Fatalf("got %q, want story option ID", got)
	}
	if got := findWorkItemTypeOptionID(options, "task"); got != "01950000-0000-7000-8000-000000000002" {
		t.Fatalf("got %q, want task option ID", got)
	}
	if got := findWorkItemTypeOptionID(options, "不存在"); got != "" {
		t.Fatalf("got %q, want empty string", got)
	}
}
