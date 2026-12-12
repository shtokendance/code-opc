package pm

import "testing"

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
