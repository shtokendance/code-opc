package daemon

import (
	"io"
	"log/slog"
	"testing"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
)

func TestGateResumeToReachableSession_Builtin(t *testing.T) {
	t.Parallel()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	task := &Task{
		PriorSessionID: "builtin-2067abfec9ac5746",
		PriorWorkDir:   t.TempDir(),
	}
	taskCtx := &execenv.TaskContextForEnv{PriorSessionResumed: true}

	if !gateResumeToReachableSession(task, taskCtx, "builtin", t.TempDir(), true, false, false, false, logger) {
		t.Fatal("expected builtin session to be reachable across different task workdirs")
	}
	if task.PriorSessionID != "builtin-2067abfec9ac5746" || !taskCtx.PriorSessionResumed || task.PriorSessionResumeUnavailable {
		t.Fatalf("unexpected task/taskCtx state after reachable builtin resume: %+v %+v", task, taskCtx)
	}

	taskUnavailable := &Task{
		PriorSessionID: "builtin-2067abfec9ac5746",
		PriorWorkDir:   t.TempDir(),
	}
	taskCtxUnavailable := &execenv.TaskContextForEnv{PriorSessionResumed: true}

	if gateResumeToReachableSession(taskUnavailable, taskCtxUnavailable, "builtin", t.TempDir(), false, false, false, false, logger) {
		t.Fatal("expected builtin session to be unreachable when sessionHomeReachable is false")
	}
	if taskUnavailable.PriorSessionID != "" || taskCtxUnavailable.PriorSessionResumed || !taskUnavailable.PriorSessionResumeUnavailable {
		t.Fatalf("expected PriorSessionID cleared and unavailable flag set: %+v %+v", taskUnavailable, taskCtxUnavailable)
	}
}
