package service

import (
	"context"
	"testing"
	"time"
)

func TestStartAccountStatusMonitorExitsOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	done := runAccountStatusMonitor(ctx, time.Hour, func() {})
	cancel()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("account status monitor did not exit after context cancellation")
	}

	// Ensure exported entry point compiles and accepts context.Context.
	ctx2, cancel2 := context.WithCancel(context.Background())
	StartAccountStatusMonitor(ctx2)
	cancel2()
}
