package sbctl

import (
	"context"
	"path/filepath"
	"strings"
	"time"
)

type subscriptionMetrics struct {
	At       int64             `json:"at"`
	Requests map[string]uint64 `json:"requests"`
	Dropped  uint64            `json:"dropped"`
}

// The public process writes counters to the existing audit volume. The
// controller only reads this volume, and never trusts arbitrary metric labels.
func (m *metricsRegistry) writeSubscriptionMetrics(store PublicStore) {
	snapshot := subscriptionMetrics{At: time.Now().Unix(), Requests: map[string]uint64{}, Dropped: m.accessDrops.Load()}
	m.mu.Lock()
	for key, count := range m.subReqs {
		snapshot.Requests[key] = count
	}
	m.mu.Unlock()
	atomicWrite(filepath.Join(store.accessDir(), ".metrics.json"), canonical(snapshot), 0644)
}

func exportSubscriptionMetrics(ctx context.Context, store PublicStore) {
	defer recoverRuntimePanic("subscription_metrics")
	var lastPayload string
	var lastWrite time.Time
	for {
		if err := Attempt(func() {
			snapshot := subscriptionMetrics{At: time.Now().Unix(), Requests: map[string]uint64{}, Dropped: globalMetrics.accessDrops.Load()}
			globalMetrics.mu.Lock()
			for key, count := range globalMetrics.subReqs {
				snapshot.Requests[key] = count
			}
			globalMetrics.mu.Unlock()
			sig := string(canonical(M{"requests": snapshot.Requests, "dropped": snapshot.Dropped}))
			if sig == lastPayload && !lastWrite.IsZero() && time.Since(lastWrite) < 10*time.Second {
				return
			}
			atomicWrite(filepath.Join(store.accessDir(), ".metrics.json"), canonical(snapshot), 0644)
			lastPayload = sig
			lastWrite = time.Now()
		}); err != nil {
			logInternalError("subscription_metrics", err)
		}
		if stopped(ctx, 5*time.Second) {
			return
		}
	}
}

func readSubscriptionMetrics(store PublicStore) (subscriptionMetrics, bool) {
	var snapshot subscriptionMetrics
	err := Attempt(func() {
		decode(readLimited(filepath.Join(store.accessDir(), ".metrics.json"), 16384), &snapshot)
	})
	age := time.Now().Unix() - snapshot.At
	if err != nil || age < 0 || age > 20 || snapshot.Requests == nil {
		return subscriptionMetrics{}, false
	}
	for key := range snapshot.Requests {
		format, status, ok := strings.Cut(key, "\x00")
		if !ok || (!contains(subscriptionFiles, format) && format != "adaptive" && format != "invalid") ||
			(status != "delivered" && status != "blocked_bot") {
			return subscriptionMetrics{}, false
		}
	}
	return snapshot, true
}
