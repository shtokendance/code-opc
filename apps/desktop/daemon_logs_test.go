package main

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestBuildDaemonLogsZip(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "daemon.log"), []byte("main daemon log\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	profileDir := filepath.Join(dir, "profiles", "desktop-code-opc.benlai.com")
	if err := os.MkdirAll(profileDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(profileDir, "daemon.log"), []byte("profile daemon log\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Non-log files must not be included.
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(`{"token":"secret"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	zipBytes, count, err := buildDaemonLogsZip(dir)
	if err != nil {
		t.Fatalf("buildDaemonLogsZip failed: %v", err)
	}
	if count != 2 {
		t.Fatalf("added file count = %d, want 2", count)
	}

	zr, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
	if err != nil {
		t.Fatalf("zip.NewReader failed: %v", err)
	}
	got := make(map[string]string)
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		var b bytes.Buffer
		_, _ = b.ReadFrom(rc)
		_ = rc.Close()
		got[f.Name] = b.String()
	}

	if got["daemon.log"] != "main daemon log\n" {
		t.Errorf("daemon.log = %q, want main daemon log", got["daemon.log"])
	}
	if got["profiles/desktop-code-opc.benlai.com/daemon.log"] != "profile daemon log\n" {
		t.Errorf("profile daemon.log = %q, want profile daemon log", got["profiles/desktop-code-opc.benlai.com/daemon.log"])
	}
	if _, ok := got["meta.txt"]; !ok {
		t.Errorf("expected meta.txt in archive")
	}
	if _, ok := got["config.json"]; ok {
		t.Errorf("config.json must not be included in log archive")
	}
}
