//go:build !windows

package daemon

import (
	"context"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

func osMachineHardwareUUID() string {
	if runtime.GOOS == "darwin" {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		out, err := exec.CommandContext(ctx, "ioreg", "-rd1", "-c", "IOPlatformExpertDevice").Output()
		if err != nil {
			return ""
		}
		for _, line := range strings.Split(string(out), "\n") {
			if strings.Contains(line, `"IOPlatformUUID"`) {
				parts := strings.Split(line, `"`)
				if len(parts) >= 4 {
					if u := strings.TrimSpace(parts[3]); u != "" {
						return strings.ToLower(u)
					}
				}
			}
		}
		return ""
	}

	for _, p := range []string{"/etc/machine-id", "/var/lib/dbus/machine-id"} {
		if raw, err := os.ReadFile(p); err == nil {
			if s := strings.TrimSpace(string(raw)); s != "" {
				return strings.ToLower(s)
			}
		}
	}
	return ""
}
