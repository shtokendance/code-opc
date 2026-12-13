package pm

import (
	"reflect"
	"testing"

	"github.com/google/uuid"
)

func TestIsTaskWorkItemTypeKey(t *testing.T) {
	if isTaskWorkItemTypeKey("") || isTaskWorkItemTypeKey("  ") || isTaskWorkItemTypeKey("sprint") || isTaskWorkItemTypeKey("SPRINT") {
		t.Fatal("empty and sprint keys must not be treated as task work item types")
	}
	for _, k := range []string{"story", "issue", "sub_task", "66a8custom"} {
		if !isTaskWorkItemTypeKey(k) {
			t.Fatalf("expected %q to be treated as task work item type", k)
		}
	}
}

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

func TestBuildWorkItemTypeSpecsFromSchema(t *testing.T) {
	schema := &SpaceSchema{
		WorkItemTypes: []RemoteWorkItemType{
			{Key: "story", Name: "产品需求"},
			{Key: "issue", Name: "线上故障"},
			{Key: "sprint", Name: "迭代"},
			{Key: "66a8custom", Name: "技术架构"},
		},
	}

	got := buildWorkItemTypeSpecsFromSchema([]string{"story", "STORY", "sprint", "issue", "66a8custom", "sub_task"}, schema)
	want := []workItemTypeSpec{
		{Key: "story", Name: "产品需求"},
		{Key: "issue", Name: "线上故障"},
		{Key: "66a8custom", Name: "技术架构"},
		{Key: "sub_task", Name: "任务"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("buildWorkItemTypeSpecsFromSchema = %+v, want %+v", got, want)
	}

	if onlySprint := buildWorkItemTypeSpecsFromSchema([]string{"sprint"}, schema); len(onlySprint) != 0 {
		t.Fatalf("sprint-only selection should produce zero specs, got %+v", onlySprint)
	}
}

func TestMergeWorkItemTypeOptions_MappedUUIDsRenamesAndIdempotency(t *testing.T) {
	specs := []workItemTypeSpec{
		{Key: "story", Name: "需求"},
		{Key: "issue", Name: "缺陷"},
		{Key: "sprint", Name: "迭代"},
	}
	merged, resolved, changed := mergeWorkItemTypeOptions(nil, specs, nil)
	if !changed {
		t.Fatal("expected initial merge to report changed=true")
	}
	if len(merged) != 2 {
		t.Fatalf("len(merged) = %d, want 2 (sprint must be skipped)", len(merged))
	}
	for _, opt := range merged {
		if _, err := uuid.Parse(opt.ID); err != nil {
			t.Fatalf("option %q has invalid UUID %q: %v", opt.Name, opt.ID, err)
		}
		if len(opt.Color) != 7 || opt.Color[0] != '#' {
			t.Fatalf("option %q has invalid color %q", opt.Name, opt.Color)
		}
	}
	if resolved["story"] != merged[0].ID || resolved["issue"] != merged[1].ID {
		t.Fatalf("unexpected resolved mapping: %+v", resolved)
	}
	if _, hasSprint := resolved["sprint"]; hasSprint {
		t.Fatal("sprint must never be added to resolved option mapping")
	}

	// Re-merging with same specs and mapped IDs must be idempotent.
	second, resolved2, changed2 := mergeWorkItemTypeOptions(merged, []workItemTypeSpec{
		{Key: "story", Name: " 需求 "},
		{Key: "issue", Name: "缺陷"},
	}, resolved)
	if changed2 {
		t.Fatal("expected idempotent merge to report changed=false")
	}
	if !reflect.DeepEqual(resolved2, resolved) || len(second) != 2 {
		t.Fatalf("unexpected idempotent result: len=%d resolved=%+v", len(second), resolved2)
	}

	// Renaming "需求" -> "产品需求" in Feishu reuses existing mapped option UUID and updates Name.
	renamed, resolvedRenamed, changedRename := mergeWorkItemTypeOptions(second, []workItemTypeSpec{
		{Key: "story", Name: "产品需求"},
	}, resolved)
	if !changedRename {
		t.Fatal("expected rename via mapped option ID to report changed=true")
	}
	if renamed[0].ID != merged[0].ID || renamed[0].Name != "产品需求" || resolvedRenamed["story"] != merged[0].ID {
		t.Fatalf("rename should preserve option ID and update name, got %+v resolved=%+v", renamed, resolvedRenamed)
	}

	// Adding a custom type preserves existing IDs and appends the new option with valid UUID.
	custom, resolvedCustom, changed3 := mergeWorkItemTypeOptions(renamed, []workItemTypeSpec{
		{Key: "66a8custom", Name: "Task"},
		{Key: "story", Name: "产品需求"},
	}, resolvedRenamed)
	if !changed3 || len(custom) != 3 {
		t.Fatalf("expected custom append changed=true len=3, got changed=%v len=%d", changed3, len(custom))
	}
	if custom[0].ID != merged[0].ID || custom[2].Name != "Task" || resolvedCustom["66a8custom"] != custom[2].ID {
		t.Fatalf("unexpected custom options: %+v resolved=%+v", custom, resolvedCustom)
	}
	if _, err := uuid.Parse(custom[2].ID); err != nil {
		t.Fatalf("custom option has invalid UUID %q: %v", custom[2].ID, err)
	}
}

func TestWorkItemTypeFieldMappingHelpers(t *testing.T) {
	propID := "01950000-0000-7000-8000-000000000010"
	storyOpt := "01950000-0000-7000-8000-000000000001"
	customOpt := "01950000-0000-7000-8000-000000000002"

	base := map[string]string{"other_key": "keep_me"}
	fm, changed := applyWorkItemTypeFieldMapping(base, propID, map[string]string{
		"story":      storyOpt,
		"66a8custom": customOpt,
		"sprint":     "should-ignore",
	})
	if !changed {
		t.Fatal("expected initial applyWorkItemTypeFieldMapping changed=true")
	}
	if fm["other_key"] != "keep_me" {
		t.Fatalf("unrelated key lost: %+v", fm)
	}
	if workItemTypePropertyIDFromFieldMap(fm) != propID {
		t.Fatalf("property id = %q, want %q", workItemTypePropertyIDFromFieldMap(fm), propID)
	}
	if workItemTypeOptionIDFromFieldMap(fm, "STORY") != storyOpt {
		t.Fatalf("case-insensitive lookup failed")
	}
	if workItemTypeKeyForOptionID(fm, customOpt) != "66a8custom" {
		t.Fatalf("reverse lookup got %q, want 66a8custom", workItemTypeKeyForOptionID(fm, customOpt))
	}
	if _, changedAgain := applyWorkItemTypeFieldMapping(fm, propID, map[string]string{"story": storyOpt}); changedAgain {
		t.Fatal("re-applying existing subset should report changed=false")
	}
	if hasMissingWorkItemTypeMapping([]string{"story", "sprint"}, fm) {
		t.Fatal("expected complete mapping for story (sprint ignored)")
	}
	if !hasMissingWorkItemTypeMapping([]string{"story", "issue"}, fm) {
		t.Fatal("expected missing mapping detected for unmapped issue type")
	}
	if hasMissingWorkItemTypeMapping([]string{"sprint"}, nil) {
		t.Fatal("sprint-only sync must not report missing work item type mapping")
	}

	mergedUI := mergePreservedFieldMapping(fm, map[string]string{"extra": "v"})
	if mergedUI[fieldMapWorkItemTypePropertyID] != propID || mergedUI["extra"] != "v" {
		t.Fatalf("mergePreservedFieldMapping failed to preserve previous mapping: %+v", mergedUI)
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
