package services

import (
	"context"
	"errors"
	"io"
	"slices"
	"sync"
)

// StartClose is a subset of the [Service] interface.
type StartClose interface {
	Start(context.Context) error
	Close() error
}

// MultiStart is a utility for starting multiple [StartClose] services sequentially.
// Started services are tracked internally so they can be closed in reverse order if any service fails to start.
type MultiStart struct {
	started []StartClose
}

// Start attempts to start all services in srvcs in order. If any service fails to start,
// previously started services are closed via [MultiStart.Close] and the combined error is returned.
func (m *MultiStart) Start(ctx context.Context, srvcs ...StartClose) (err error) {
	for _, s := range srvcs {
		err = m.start(ctx, s)
		if err != nil {
			return err
		}
	}
	return
}

func (m *MultiStart) start(ctx context.Context, s StartClose) (err error) {
	err = s.Start(ctx)
	if err != nil {
		err = errors.Join(err, m.Close())
	} else {
		m.started = append(m.started, s)
	}
	return
}

// Close closes all started services, in reverse order.
func (m *MultiStart) Close() (err error) {
	for _, s := range slices.Backward(m.started) {

		err = errors.Join(err, s.Close())
	}
	return
}

// CloseBecause calls [MultiStart.Close] and returns reason joined with any close errors.
func (m *MultiStart) CloseBecause(reason error) (err error) {
	return errors.Join(reason, m.Close())
}

// CloseAll closes all elements concurrently and joins any returned errors.
// Use this when you have heterogeneous types implementing [io.Closer].
func CloseAll(cs ...io.Closer) error {
	return multiCloser[io.Closer](cs).Close()
}

// MultiCloser returns an [io.Closer] that closes all elements in cs concurrently and joins any errors.
// Use this when you have a slice of a concrete type implementing [io.Closer]; for mixed types, see [CloseAll].
func MultiCloser[C io.Closer](cs []C) io.Closer {
	return multiCloser[C](cs)
}

type multiCloser[C io.Closer] []C

// Close closes all elements concurrently and joins any returned errors as one.
func (m multiCloser[C]) Close() (err error) {
	if len(m) == 0 {
		return nil
	}
	var wg sync.WaitGroup
	wg.Add(len(m))
	errs := make(chan error, len(m))
	for _, s := range m {
		go func(c io.Closer) {
			defer wg.Done()
			if e := c.Close(); e != nil {
				errs <- e
			}
		}(s)
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		err = errors.Join(err, e)
	}
	return
}
