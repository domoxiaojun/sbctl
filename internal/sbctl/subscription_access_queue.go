package sbctl

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

type accessFlushTarget struct {
	store PublicStore
	key   string
	lines []string
}

type asyncAccessWriter struct {
	flushMu      sync.Mutex
	mu           sync.Mutex
	started      bool
	pending      map[string][]string
	flushing     map[string][]string
	meta         map[string]PublicStore
	botDedupe    map[string]time.Time
	order        []string
	totalPending int
	wakeCh       chan struct{}
}

var publicAccessWriter = &asyncAccessWriter{
	pending:   map[string][]string{},
	flushing:  map[string][]string{},
	meta:      map[string]PublicStore{},
	botDedupe: map[string]time.Time{},
	wakeCh:    make(chan struct{}, 1),
}

func (w *asyncAccessWriter) ensureStarted() {
	w.mu.Lock()
	if w.started {
		w.mu.Unlock()
		return
	}
	w.started = true
	w.mu.Unlock()
	go func() {
		defer recoverRuntimePanic("public-access-writer")
		for {
			// Sleep completely when idle (0 wakeups/sec). Once an item arrives,
			// coalesce writes for up to 50ms unless the high-water mark triggers an immediate flush.
			<-w.wakeCh
			w.mu.Lock()
			urgent := w.totalPending >= 32
			w.mu.Unlock()
			if !urgent {
				timer := time.NewTimer(50 * time.Millisecond)
				select {
				case <-w.wakeCh:
					timer.Stop()
				case <-timer.C:
				}
			}
			w.flushOnce()
			// Drain any items enqueued while flushing.
			w.mu.Lock()
			more := w.totalPending > 0
			w.mu.Unlock()
			if more {
				select {
				case w.wakeCh <- struct{}{}:
				default:
				}
			}
		}
	}()
}

func (w *asyncAccessWriter) enqueue(store PublicStore, key, clientIP, status, line string) {
	w.ensureStarted()
	dir := store.accessDir()
	k := dir + "\x00" + key
	nowTime := time.Now()
	w.mu.Lock()
	if status == "blocked_bot" {
		botKey := k + "\x00" + clientIP
		if prev, ok := w.botDedupe[botKey]; ok && nowTime.Sub(prev) < 5*time.Second {
			w.mu.Unlock()
			return
		}
		if len(w.botDedupe) >= 2048 {
			w.botDedupe = map[string]time.Time{}
		}
		w.botDedupe[botKey] = nowTime
	}
	if w.totalPending >= 512 {
		dropped := false
		for len(w.order) > 0 {
			oldest := w.order[0]
			w.order = w.order[1:]
			if q := w.pending[oldest]; len(q) > 0 {
				w.pending[oldest] = q[1:]
				w.totalPending--
				if len(w.pending[oldest]) == 0 {
					delete(w.pending, oldest)
					delete(w.meta, oldest)
				}
				dropped = true
				break
			}
		}
		if dropped {
			globalMetrics.accessDrops.Add(1)
			getLogger().Debug("public_access_buffer_overflow", "limit", 512)
		}
	}
	q := append(w.pending[k], line)
	if len(q) > 50 {
		excess := len(q) - 50
		q = q[excess:]
		w.totalPending -= excess
		globalMetrics.accessDrops.Add(uint64(excess))
	}
	wasEmpty := w.totalPending == 0
	w.pending[k] = q
	w.meta[k] = store
	w.order = append(w.order, k)
	w.totalPending++
	shouldWake := wasEmpty || w.totalPending >= 32
	w.mu.Unlock()
	if shouldWake {
		select {
		case w.wakeCh <- struct{}{}:
		default:
		}
	}
}

func (w *asyncAccessWriter) drop(accessDir, key string) {
	k := accessDir + "\x00" + key
	w.mu.Lock()
	if q := w.pending[k]; len(q) > 0 {
		w.totalPending -= len(q)
		if w.totalPending < 0 {
			w.totalPending = 0
		}
	}
	delete(w.pending, k)
	delete(w.flushing, k)
	delete(w.meta, k)
	w.mu.Unlock()
}

func (w *asyncAccessWriter) snapshot(accessDir, key string) []string {
	k := accessDir + "\x00" + key
	w.mu.Lock()
	var out []string
	if f := w.flushing[k]; len(f) > 0 {
		out = append(out, f...)
	}
	if p := w.pending[k]; len(p) > 0 {
		out = append(out, p...)
	}
	w.mu.Unlock()
	return out
}

func (w *asyncAccessWriter) flushOnce() {
	// Shutdown must wait for the in-flight write before draining the last batch.
	w.flushMu.Lock()
	defer w.flushMu.Unlock()
	w.mu.Lock()
	if len(w.pending) == 0 {
		w.mu.Unlock()
		return
	}
	byDir := map[string][]accessFlushTarget{}
	flushedKeys := make([]string, 0, len(w.pending))
	for k, lines := range w.pending {
		if len(lines) == 0 {
			continue
		}
		store := w.meta[k]
		idx := strings.IndexByte(k, 0)
		if idx <= 0 {
			continue
		}
		key := k[idx+1:]
		cloned := slices.Clone(lines)
		w.flushing[k] = cloned
		flushedKeys = append(flushedKeys, k)
		dir := store.accessDir()
		byDir[dir] = append(byDir[dir], accessFlushTarget{store: store, key: key, lines: cloned})
	}
	w.pending = map[string][]string{}
	w.meta = map[string]PublicStore{}
	w.order = nil
	w.totalPending = 0
	w.mu.Unlock()

	defer func() {
		w.mu.Lock()
		for _, k := range flushedKeys {
			delete(w.flushing, k)
		}
		w.mu.Unlock()
	}()

	for _, targets := range byDir {
		if len(targets) == 0 {
			continue
		}
		sampleStore := targets[0].store
		if err := Attempt(func() {
			unlock := sampleStore.AccessLock()
			defer unlock()
			idx := sampleStore.cachedCurrent()
			accessDir := sampleStore.accessDir()
			needPrune := accessPruneDue(accessDir, time.Now())
			for _, target := range targets {
				if len(mapping(idx[target.key])) == 0 {
					continue
				}
				accessPath := filepath.Join(accessDir, target.key+".jsonl")
				isNewFile := !exists(accessPath)
				var lines []string
				if !isNewFile {
					for _, line := range strings.Split(strings.TrimSpace(string(read(accessPath))), "\n") {
						if strings.TrimSpace(line) != "" {
							lines = append(lines, line)
						}
					}
				}
				lines = append(lines, target.lines...)
				if len(lines) > 50 {
					lines = lines[len(lines)-50:]
				}
				atomicWrite(accessPath, []byte(strings.Join(lines, "\n")+"\n"), 0644)
				if isNewFile {
					needPrune = true
				}
			}
			nowTime := time.Now()
			if needPrune {
				if entries, err := os.ReadDir(accessDir); err == nil {
					for _, entry := range entries {
						if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".jsonl") {
							continue
						}
						staleKey := strings.TrimSuffix(entry.Name(), ".jsonl")
						if hashRE.MatchString(staleKey) && idx[staleKey] == nil {
							_ = os.Remove(filepath.Join(accessDir, entry.Name()))
						}
					}
					markAccessPruned(accessDir, nowTime)
				}
			}
		}); err != nil {
			logInternalError("public_access_flush", err)
		}
	}
}
