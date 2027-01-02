package sbctl

import (
	"sbctl/internal/publicstore"
	"sbctl/internal/subrender"
)

func init() {
	publicstore.SetHooks(publicstore.Hooks{
		OnAccessDrop:   func(n uint64) { globalMetrics.accessDrops.Add(n) },
		OnError:        func(c string, err error) { logInternalError(c, err) },
		OnRecoverPanic: func(c string, r any) { getLogger().Error("goroutine_panic_recovered", "component", c, "panic", r) },
		OnObserveSub:   func(f, s string) { globalMetrics.observeSub(f, s) },
	})
}

const maxPublicIndexBytes = publicstore.MaxPublicIndexBytes

var subscriptionFiles = subrender.SubscriptionFiles

type PublicStore = publicstore.Store
type PublicIndexBatch = publicstore.IndexBatch

type compatAccessWriter struct{}

func (compatAccessWriter) flushOnce() { publicstore.FlushAccess() }

var publicAccessWriter = compatAccessWriter{}

func publicationManifest(files map[string]string) M {
	return publicstore.PublicationManifest(files)
}

func newStoppedAccessWriter() *publicstore.AsyncAccessWriter {
	return publicstore.NewStoppedAccessWriter()
}
