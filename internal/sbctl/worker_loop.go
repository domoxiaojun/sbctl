package sbctl

import (
	"context"
	"time"
)

// Run drives the outbox and the node job queue until ctx ends, keeping up to
// parallel tasks in flight. The claim queries never hand out two authorization
// tasks or two node jobs for one node, nor an authorization task next to a job
// that changes that node, so a slow or unreachable node no longer delays
// authorization and revocation elsewhere.
func (w *Worker) Run(ctx context.Context, parallel int) {
	w.run(ctx, parallel, newControlAlertWebhook(w.Control))
}

func (w *Worker) run(ctx context.Context, parallel int, hook *alertWebhook) {
	setupErr := Attempt(hook.configure)
	if hook.ctrl != nil || hook.url != "" || setupErr != nil {
		done := make(chan struct{})
		noticeCtx, cancel := context.WithCancel(ctx)
		go func() {
			defer close(done)
			defer recoverRuntimePanic("alert_webhook")
			for setupErr != nil {
				logInternalError("alert_webhook", setupErr)
				if stopped(noticeCtx, time.Second) {
					return
				}
				setupErr = Attempt(hook.configure)
			}
			if hook.ctrl != nil || hook.url != "" {
				hook.run(noticeCtx)
			}
		}()
		defer func() { cancel(); <-done }()
	}
	if parallel < 1 {
		parallel = 1
	}
	// Node jobs can run for minutes. Keep one slot they cannot take, so a
	// revocation never waits behind a full set of maintenance tasks.
	jobLimit := max(1, parallel-1)
	finished := make(chan bool, parallel)
	running, jobs, settled := 0, 0, false
	syncing := false
	syncDone := make(chan struct{}, 1)
	settle := func(job bool) {
		running--
		if job {
			jobs--
		}
		settled = true
	}
	start := func(job bool, fn func()) {
		running++
		if job {
			jobs++
		}
		go func() {
			defer func() { finished <- job }()
			defer recoverRuntimePanic("control_worker")
			if err := Attempt(fn); err != nil {
				logInternalError("control_worker", err)
			}
		}()
	}
	last := time.Time{}
	lastConfigSync := time.Time{}
	lastPrune := time.Time{}
	var nextTLSCheckAt time.Time
	if w.Control.Settings.TLSAutoCheckHours > 0 {
		nextTLSCheckAt = time.Now().Add(2 * time.Minute)
	}
	nextEndpointProbeAt := time.Now().Add(3 * time.Minute)
	nextLeakCheckAt := time.Now().Add(2 * time.Minute)
	hub := w.Control.hub()
	hub.startWorker()
	defer hub.stopWorker()
	for {
		hub.beatWorker()
		claimed := false
		err := Attempt(func() {
			for running < parallel {
				task := w.Claim()
				if task == nil {
					break
				}
				claimed = true
				start(false, func() { w.Deliver(task) })
			}
			for running < parallel && jobs < jobLimit {
				job := w.ClaimNodeJob()
				if job == nil {
					break
				}
				claimed = true
				start(true, func() { w.RunNodeJob(job) })
			}
			if settled || time.Since(last) > 5*time.Second {
				w.Reconcile()
				settled, last = false, time.Now()
			}
			if !syncing && time.Since(lastConfigSync) > 5*time.Second {
				syncing = true
				lastConfigSync = time.Now()
				go func() {
					defer func() { syncDone <- struct{}{} }()
					defer recoverRuntimePanic("config_sync")
					var unreachable map[string]bool
					if err := Attempt(func() { unreachable = w.syncConfigSnapshots() }); err != nil {
						logInternalError("config_sync", err)
					}
					if err := Attempt(func() { w.syncProtocolCatalogs(unreachable) }); err != nil {
						logInternalError("protocol_catalog_sync", err)
					}
				}()
			}
			if lastPrune.IsZero() || time.Since(lastPrune) >= 10*time.Minute {
				w.pruneControlHistory()
				lastPrune = time.Now()
			}
			if !nextTLSCheckAt.IsZero() && !time.Now().Before(nextTLSCheckAt) {
				nextTLSCheckAt = time.Now().Add(time.Duration(w.Control.Settings.TLSAutoCheckHours) * time.Hour)
				if !w.tlsCheckRunning.Swap(true) {
					go w.runAutoTLSCheck(ctx)
				}
			}
			if !time.Now().Before(nextEndpointProbeAt) {
				nextEndpointProbeAt = time.Now().Add(15 * time.Minute)
				if !w.probeRunning.Swap(true) {
					go w.runAutoEndpointProbe(ctx)
				}
			}
			if !time.Now().Before(nextLeakCheckAt) {
				nextLeakCheckAt = time.Now().Add(2 * time.Minute)
				w.checkSubscriptionLeaks()
			}
		})
		delay := time.Second
		if claimed {
			delay = 50 * time.Millisecond
		}
		if err != nil {
			logInternalError("control_worker", err)
			delay = time.Second
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			// Give short calls a moment to finish. A lease that is still held when
			// the process exits simply expires and the task is claimed again.
			grace := time.After(8 * time.Second)
			for running > 0 || syncing {
				select {
				case job := <-finished:
					settle(job)
				case <-syncDone:
					syncing = false
				case <-grace:
					return
				}
			}
			return
		case <-w.Control.hub().WorkSignal():
			timer.Stop()
		case job := <-finished:
			timer.Stop()
			settle(job)
		case <-syncDone:
			timer.Stop()
			syncing = false
			lastConfigSync = time.Now()
		case <-timer.C:
		}
		for more := true; more; {
			select {
			case job := <-finished:
				settle(job)
			case <-syncDone:
				syncing = false
				lastConfigSync = time.Now()
			default:
				more = false
			}
		}
	}
}
