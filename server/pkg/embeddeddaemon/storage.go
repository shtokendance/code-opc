package embeddeddaemon

import (
	"context"
	"errors"
	"strings"

	"github.com/multica-ai/multica/server/internal/daemon"
)

type StorageReportOptions = daemon.StorageReportOptions
type StorageReport = daemon.DiskUsageReport
type StorageCleanRequest = daemon.StorageCleanRequest
type StorageCleanResponse = daemon.StorageCleanResponse
type StorageCleanItemResult = daemon.StorageCleanItemResult

// StorageReportResult mirrors the desktop frontend StorageFetchResult contract.
type StorageReportResult struct {
	OK     bool           `json:"ok"`
	Report *StorageReport `json:"report,omitempty"`
	Source string         `json:"source,omitempty"`
	Error  string         `json:"error,omitempty"`
}

// StorageCleanResult mirrors the desktop frontend StorageCleanResult contract.
type StorageCleanResult struct {
	OK     bool                  `json:"ok"`
	Result *StorageCleanResponse `json:"result,omitempty"`
	Error  string                `json:"error,omitempty"`
}

func (m *Manager) runningDaemon(profile string) *daemon.Daemon {
	m.mu.Lock()
	inst, exists := m.instances[profile]
	m.mu.Unlock()
	if !exists || inst == nil {
		return nil
	}
	select {
	case <-inst.done:
		return nil
	default:
		return inst.daemon
	}
}

func normalizeStorageReport(r *StorageReport) {
	if r == nil {
		return
	}
	if r.Tasks == nil {
		r.Tasks = []daemon.TaskDiskUsage{}
	}
	if r.Workspaces == nil {
		r.Workspaces = []daemon.WorkspaceDiskUsage{}
	}
}

// WorkspacesRoot returns the managed workspaces root directory for profile.
func (m *Manager) WorkspacesRoot(profile string) (string, error) {
	if d := m.runningDaemon(profile); d != nil && d.WorkspacesRoot() != "" {
		return d.WorkspacesRoot(), nil
	}
	return daemon.ResolveWorkspacesRoot(profile, "")
}

// GetStorageReport computes the local storage report for profile. When the
// embedded daemon is running, it queries the live daemon (with active-task
// protection and optional Git status); otherwise it performs a read-only disk scan.
func (m *Manager) GetStorageReport(ctx context.Context, profile string, opts StorageReportOptions) (*StorageReport, string, error) {
	if d := m.runningDaemon(profile); d != nil {
		report, err := d.BuildStorageReport(ctx, opts)
		if err != nil {
			return nil, "", err
		}
		normalizeStorageReport(&report)
		return &report, "daemon", nil
	}

	root, err := daemon.ResolveWorkspacesRoot(profile, "")
	if err != nil {
		return nil, "", err
	}
	report, err := daemon.ScanDiskUsage(root, daemon.ArtifactPatternsFromEnv())
	if err != nil {
		return nil, "", err
	}
	report.MaxBytes = daemon.GCMaxBytesFromEnv()
	normalizeStorageReport(&report)
	return &report, "cli", nil
}

// CleanStorage executes targeted or safe batch storage cleanup through the
// running embedded daemon for profile.
func (m *Manager) CleanStorage(ctx context.Context, profile string, req StorageCleanRequest) (*StorageCleanResponse, error) {
	d := m.runningDaemon(profile)
	if d == nil {
		return nil, errors.New("Start the local daemon to clean workspace directories.")
	}
	if strings.TrimSpace(req.Mode) == "" {
		req.Mode = "safe_gc"
	}
	resp, err := d.CleanStorage(ctx, req)
	if err != nil {
		return nil, err
	}
	if resp.Items == nil {
		resp.Items = []StorageCleanItemResult{}
	}
	return &resp, nil
}
