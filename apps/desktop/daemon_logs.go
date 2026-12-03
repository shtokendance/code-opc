package main

import (
	"archive/zip"
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

// collectDaemonLogFiles returns sorted paths of daemon log files under configDir.
func collectDaemonLogFiles(configDir string) []string {
	if strings.TrimSpace(configDir) == "" {
		return nil
	}
	patterns := []string{
		filepath.Join(configDir, "daemon.log*"),
		filepath.Join(configDir, "profiles", "*", "daemon.log*"),
		filepath.Join(configDir, "logs", "*.log*"),
	}
	seen := make(map[string]struct{})
	var files []string
	for _, pattern := range patterns {
		matches, err := filepath.Glob(pattern)
		if err != nil {
			continue
		}
		for _, match := range matches {
			info, err := os.Stat(match)
			if err != nil || info.IsDir() {
				continue
			}
			if _, ok := seen[match]; ok {
				continue
			}
			seen[match] = struct{}{}
			files = append(files, match)
		}
	}
	sort.Strings(files)
	return files
}

// buildDaemonLogsZip packages daemon log files under configDir into an in-memory zip archive.
func buildDaemonLogsZip(configDir string) ([]byte, int, error) {
	files := collectDaemonLogFiles(configDir)
	if len(files) == 0 {
		return nil, 0, fmt.Errorf("未找到 daemon 日志文件（目录：%s）", configDir)
	}

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)

	meta := fmt.Sprintf("app_version=%s\nos=%s\narch=%s\nexported_at=%s\nconfig_dir=%s\n",
		appVersion, runtime.GOOS, runtime.GOARCH, time.Now().Format(time.RFC3339), configDir)
	if mw, err := zw.Create("meta.txt"); err == nil {
		_, _ = mw.Write([]byte(meta))
	}

	added := 0
	for _, fullPath := range files {
		data, err := os.ReadFile(fullPath)
		if err != nil {
			continue
		}
		rel, err := filepath.Rel(configDir, fullPath)
		if err != nil || strings.HasPrefix(rel, "..") {
			rel = filepath.Base(fullPath)
		}
		rel = filepath.ToSlash(rel)
		fw, err := zw.Create(rel)
		if err != nil {
			continue
		}
		if _, err := fw.Write(data); err == nil {
			added++
		}
	}
	if err := zw.Close(); err != nil {
		return nil, 0, fmt.Errorf("生成日志压缩包失败: %w", err)
	}
	if added == 0 {
		return nil, 0, fmt.Errorf("没有可读取的 daemon 日志文件")
	}
	return buf.Bytes(), added, nil
}

// ExportDaemonLogs packages local daemon logs into a zip archive and prompts the user to save it.
func (s *AppService) ExportDaemonLogs() {
	if s.app == nil {
		return
	}
	configDir := getAppConfigDir()
	zipBytes, _, err := buildDaemonLogsZip(configDir)
	if err != nil {
		s.app.Dialog.Error().
			SetTitle("获取daemon日志").
			SetMessage(err.Error()).
			Show()
		return
	}

	filename := fmt.Sprintf("codeopc-daemon-logs-%s.zip", time.Now().Format("20060102-150405"))
	dest, err := s.app.Dialog.SaveFile().
		SetFilename(filename).
		CanCreateDirectories(true).
		PromptForSingleSelection()
	if err != nil {
		s.app.Dialog.Error().
			SetTitle("获取daemon日志").
			SetMessage(fmt.Sprintf("打开保存对话框失败: %v", err)).
			Show()
		return
	}
	if dest == "" {
		return
	}
	if err := os.WriteFile(dest, zipBytes, 0o644); err != nil {
		s.app.Dialog.Error().
			SetTitle("获取daemon日志").
			SetMessage(fmt.Sprintf("保存日志失败: %v", err)).
			Show()
		return
	}
}
