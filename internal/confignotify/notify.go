// Package confignotify centralizes the config-reconcile notification contract
// shared by configuration write services.
package confignotify

import (
	"context"
	"time"
)

const routingWaitTimeout = 2 * time.Second

type Notifier interface {
	Notify()
}

type routingWaiter interface {
	NotifyAndWaitRouting(context.Context)
}

// Notify requests config reconciliation. When the controller can wait for the
// next routing load, it uses the same bounded wait as the HTTP write path so a
// committed write is visible to /fs/xml before the request returns.
func Notify(ctx context.Context, notifier Notifier) {
	if notifier == nil {
		return
	}
	if waiter, ok := notifier.(routingWaiter); ok {
		waitCtx, cancel := context.WithTimeout(ctx, routingWaitTimeout)
		defer cancel()
		waiter.NotifyAndWaitRouting(waitCtx)
		return
	}
	notifier.Notify()
}
