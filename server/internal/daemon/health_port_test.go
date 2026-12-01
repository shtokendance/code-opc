package daemon

import (
	"context"
	"io"
	"log/slog"
	"net"
	"testing"
	"time"
)

func TestServeHealthRecordsEphemeralPort(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	wantPort := ln.Addr().(*net.TCPAddr).Port

	d := &Daemon{
		cfg:    Config{HealthPort: 0},
		logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		d.serveHealth(ctx, ln, time.Now())
	}()

	deadline := time.Now().Add(2 * time.Second)
	for d.effectiveHealthPort() != wantPort && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	got := d.effectiveHealthPort()
	cancel()
	<-done

	if got != wantPort {
		t.Fatalf("effectiveHealthPort() = %d, want %d", got, wantPort)
	}
}
