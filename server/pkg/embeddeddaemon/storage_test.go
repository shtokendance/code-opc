package embeddeddaemon

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
)

func TestGetStorageReportAndCleanOffline(t *testing.T) {
	mgr := NewManager(nil)

	t.Run("existing workspaces root", func(t *testing.T) {
		wsRoot := t.TempDir()
		t.Setenv("CODEOPC_WORKSPACES_ROOT", wsRoot)

		report, source, err := mgr.GetStorageReport(context.Background(), "offline-test", StorageReportOptions{
			IncludeGit: false,
			Refresh:    true,
		})
		if err != nil {
			t.Fatalf("GetStorageReport offline failed: %v", err)
		}
		if source != "cli" {
			t.Fatalf("expected source 'cli', got %q", source)
		}
		if report == nil || report.Tasks == nil || report.Workspaces == nil {
			t.Fatalf("expected non-nil report with initialized slices, got %+v", report)
		}
		if report.MaxBytes <= 0 {
			t.Fatalf("expected positive MaxBytes, got %d", report.MaxBytes)
		}
	})

	t.Run("missing workspaces root returns empty report", func(t *testing.T) {
		missingRoot := filepath.Join(t.TempDir(), "does-not-exist")
		t.Setenv("CODEOPC_WORKSPACES_ROOT", missingRoot)

		report, source, err := mgr.GetStorageReport(context.Background(), "offline-missing", StorageReportOptions{
			IncludeGit: true,
			Refresh:    true,
		})
		if err != nil {
			t.Fatalf("expected missing root to succeed, got %v", err)
		}
		if source != "cli" || report.TotalTaskCount != 0 || report.Tasks == nil {
			t.Fatalf("unexpected report: source=%q, report=%+v", source, report)
		}
	})

	t.Run("clean while stopped returns clear error", func(t *testing.T) {
		_, err := mgr.CleanStorage(context.Background(), "offline-stopped", StorageCleanRequest{
			Mode:   "safe_gc",
			DryRun: true,
		})
		if err == nil || err.Error() != "Start the local daemon to clean workspace directories." {
			t.Fatalf("unexpected offline clean error: %v", err)
		}
	})
}

func TestStorageWithRunningEmbeddedDaemon(t *testing.T) {
	mgr := NewManager(nil)
	profile := "test-desktop-storage-" + time.Now().Format("150405.000")
	defer func() {
		if pDir, err := ProfileDir(profile); err == nil {
			_ = os.RemoveAll(pDir)
		}
	}()

	// Avoid resolving user-installed agent CLIs during test startup.
	t.Setenv("PATH", t.TempDir())

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/daemon/workspaces" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`[]`))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	wsRoot := t.TempDir()
	wsID := "11111111-1111-1111-1111-111111111111"
	taskID := "22222222-2222-2222-2222-222222222222"
	taskDir := filepath.Join(wsRoot, wsID, "chat-222222222222")
	if err := os.MkdirAll(taskDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(taskDir, "dummy.bin"), bytes.Repeat([]byte("x"), 4096), 0o644); err != nil {
		t.Fatal(err)
	}
	ownerBytes, err := json.Marshal(execenv.EnvRootOwner{
		WorkspaceID: wsID,
		TaskID:      taskID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(taskDir, ".task_owner"), ownerBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	execenv.WriteGCMeta(taskDir, execenv.GCMeta{
		Kind:        execenv.GCKindChat,
		WorkspaceID: wsID,
		CompletedAt: time.Now().Add(-48 * time.Hour),
	}, slog.Default())

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	if err := mgr.Start(ctx, DaemonOptions{
		Profile:        profile,
		ServerURL:      srv.URL,
		AuthToken:      "test_auth_token_for_storage",
		WorkspacesRoot: wsRoot,
	}); err != nil {
		t.Fatalf("mgr.Start failed: %v", err)
	}
	defer func() {
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer stopCancel()
		_ = mgr.Stop(stopCtx, profile)
	}()

	time.Sleep(250 * time.Millisecond)

	resolvedRoot, err := mgr.WorkspacesRoot(profile)
	if err != nil || resolvedRoot != wsRoot {
		t.Fatalf("WorkspacesRoot = (%q, %v), want (%q, nil)", resolvedRoot, err, wsRoot)
	}

	fastReport, source, err := mgr.GetStorageReport(ctx, profile, StorageReportOptions{
		IncludeGit: false,
		Refresh:    true,
	})
	if err != nil {
		t.Fatalf("fast GetStorageReport failed: %v", err)
	}
	if source != "daemon" || fastReport.TotalTaskCount != 1 {
		t.Fatalf("expected source=daemon and 1 task, got source=%q count=%d", source, fastReport.TotalTaskCount)
	}

	fullReport, source, err := mgr.GetStorageReport(ctx, profile, StorageReportOptions{
		IncludeGit: true,
		Refresh:    true,
	})
	if err != nil {
		t.Fatalf("full GetStorageReport failed: %v", err)
	}
	if source != "daemon" || len(fullReport.Tasks) != 1 {
		t.Fatalf("expected 1 task in full report, got %d", len(fullReport.Tasks))
	}

	dryRunResp, err := mgr.CleanStorage(ctx, profile, StorageCleanRequest{
		Mode:   "safe_gc",
		DryRun: true,
	})
	if err != nil {
		t.Fatalf("CleanStorage safe_gc dry_run failed: %v", err)
	}
	if dryRunResp == nil || !dryRunResp.DryRun {
		t.Fatalf("unexpected dryRunResp: %+v", dryRunResp)
	}

	deleteResp, err := mgr.CleanStorage(ctx, profile, StorageCleanRequest{
		Mode:        "delete",
		TargetPaths: []string{taskDir},
		Force:       true,
	})
	if err != nil {
		t.Fatalf("CleanStorage delete failed: %v", err)
	}
	if deleteResp.TotalItems != 1 {
		t.Fatalf("expected TotalItems=1, got %+v", deleteResp)
	}
	if _, statErr := os.Stat(taskDir); !os.IsNotExist(statErr) {
		t.Fatalf("expected taskDir removed, statErr=%v", statErr)
	}
}
