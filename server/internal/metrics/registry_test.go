package metrics

import "testing"

func TestRegistryExcludesDatabaseSampledMetrics(t *testing.T) {
	registry := NewRegistry(RegistryOptions{})
	families, err := registry.Gatherer.Gather()
	if err != nil {
		t.Fatalf("gather metrics: %v", err)
	}

	retired := map[string]struct{}{
		"codeopc_agent_task_queued":                               {},
		"codeopc_agent_task_running":                              {},
		"codeopc_agent_task_stuck_total":                          {},
		"codeopc_business_sampler_query_errors_total":             {},
		"codeopc_business_sampler_query_seconds":                  {},
		"codeopc_workspace_total":                                 {},
		"codeopc_seat_capacity_outbox_pending":                    {},
		"codeopc_seat_capacity_outbox_dead_lettered":              {},
		"codeopc_seat_capacity_outbox_oldest_pending_age_seconds": {},
		"codeopc_channel_media_pending_objects":                   {},
		"codeopc_channel_media_tombstoned_objects":                {},
		"codeopc_runtime_gc_blocked_observation_failed_total":     {},
		"codeopc_runtime_gc_blocked_runtimes":                     {},
		"codeopc_runtime_gc_backlog_runtimes":                     {},
	}
	for _, family := range families {
		if _, found := retired[family.GetName()]; found {
			t.Errorf("retired database-sampled metric %q is still registered", family.GetName())
		}
	}
}
