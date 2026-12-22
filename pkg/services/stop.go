package services

import (
	"context"
	"time"
)

// A StopChan signals when some work should stop.
// Use [StopRChan] if you already have a receive-only <-chan struct{}.
type StopChan chan struct{}

// NewCtx returns a [context.Background] context that is cancelled when s is closed.
func (s StopChan) NewCtx() (context.Context, context.CancelFunc) {
	return StopRChan((<-chan struct{})(s)).NewCtx()
}

// Ctx returns a derived context that is cancelled when ctx is done or s is closed.
func (s StopChan) Ctx(ctx context.Context) (context.Context, context.CancelFunc) {
	return StopRChan((<-chan struct{})(s)).Ctx(ctx)
}

// CtxWithTimeout returns a [context.Background] timeout context that is cancelled when timeout elapses or s is closed.
func (s StopChan) CtxWithTimeout(timeout time.Duration) (context.Context, context.CancelFunc) {
	return s.CtxCancel(context.WithTimeout(context.Background(), timeout))
}

// CtxCancel cancels a [context.Context] when s is closed.
func (s StopChan) CtxCancel(ctx context.Context, cancel context.CancelFunc) (context.Context, context.CancelFunc) {
	return StopRChan((<-chan struct{})(s)).CtxCancel(ctx, cancel)
}

// A StopRChan signals when some work should stop.
// This is a receive-only version of [StopChan], for converting an existing <-chan struct{}.
type StopRChan <-chan struct{}

// NewCtx returns a [context.Background] context that is cancelled when s is closed.
func (s StopRChan) NewCtx() (context.Context, context.CancelFunc) {
	return s.Ctx(context.Background())
}

// Ctx returns a derived context that is cancelled when ctx is done or s is closed.
func (s StopRChan) Ctx(ctx context.Context) (context.Context, context.CancelFunc) {
	return s.CtxCancel(context.WithCancel(ctx))
}

// CtxWithTimeout returns a [context.Background] timeout context that is cancelled when timeout elapses or s is closed.
func (s StopRChan) CtxWithTimeout(timeout time.Duration) (context.Context, context.CancelFunc) {
	return s.CtxCancel(context.WithTimeout(context.Background(), timeout))
}
