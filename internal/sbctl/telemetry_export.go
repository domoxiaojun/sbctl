package sbctl

import (
	"context"
	"time"
)

// SQLite is authoritative. The serve process coalesces derived JSON writes;
// startup always rebuilds any exports left behind by an interrupted process.
func (h *AgentHub) startTelemetryExport(parent context.Context, traffic Traffic, interval time.Duration) func() {
	ctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	signal := make(chan struct{}, 1)
	h.mu.Lock()
	h.exportSignal = signal
	h.liveMinuteFlushActive.Store(true)
	h.mu.Unlock()
	signal <- struct{}{}
	liveDone := make(chan struct{})
	go func() {
		defer close(liveDone)
		defer recoverRuntimePanic("live_minutes_flush")
		for {
			if stopped(ctx, 15*time.Second) {
				return
			}
			flushPendingLiveMinutes(traffic.Path)
		}
	}()
	go func() {
		defer close(done)
		defer recoverRuntimePanic("telemetry_export")
		retry := false
		for {
			if !retry {
				select {
				case <-ctx.Done():
					return
				case <-signal:
				}
			}
			if stopped(ctx, interval) {
				return
			}
			select {
			case <-signal:
			default:
			}
			err := Attempt(traffic.WriteExport)
			retry = err != nil
			if retry {
				logInternalError("telemetry_export", err)
			}
		}
	}()
	return func() {
		h.mu.Lock()
		h.exportSignal = nil
		h.liveMinuteFlushActive.Store(false)
		h.mu.Unlock()
		cancel()
		<-done
		<-liveDone
		flushPendingLiveMinutes(traffic.Path)
		traffic.WriteExport()
	}
}
func (h *AgentHub) publishTelemetry(traffic Traffic) {
	h.mu.RLock()
	sig := h.exportSignal
	if sig != nil {
		select {
		case sig <- struct{}{}:
		default:
		}
	}
	h.mu.RUnlock()
	if sig == nil {
		traffic.WriteExport()
	}
}
