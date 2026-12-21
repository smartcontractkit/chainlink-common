package services

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
)

// defaultErrorBufferCap is the default cap on the errors an error buffer can store at any time
const defaultErrorBufferCap = 50

type errNotStarted struct {
	state state
}

func (e *errNotStarted) Error() string {
	return fmt.Sprintf("service is %q, not started", e.state)
}

var (
	ErrAlreadyStopped      = errors.New("already stopped")
	ErrCannotStopUnstarted = errors.New("cannot stop unstarted service")
)

// StateMachine is a low-level primitive designed to be embedded in [Service] implementations.
// Default implementations of [StateMachine.Ready] and [StateMachine.Healthy] are included, as well as
// [StateMachine.StartOnce] and [StateMachine.StopOnce] helpers for implementing [Service.Start] and [Service.Close].
//
// See [New] or [NewEngine] for a higher-level wrapper that extends StateMachine and that should be preferred when applicable.
type StateMachine struct {
	state        atomic.Int32
	sync.RWMutex // lock is held during startup/shutdown, RLock is held while executing functions dependent on a particular state

	// SvcErrBuffer is an [ErrorBuffer] that lets service owners track critical errors happening in the service.
	//
	// SvcErrBuffer.SetCap(int) overrides the buffer limit from defaultErrorBufferCap.
	// SvcErrBuffer.Append(error) appends an error to the buffer.
	// SvcErrBuffer.Flush() error returns all tracked errors as a single joined error.
	SvcErrBuffer ErrorBuffer
}

// state holds the state for StateMachine
type state int32

// nolint
const (
	stateUnstarted state = iota
	stateStarted
	stateStarting
	stateStartFailed
	stateStopping
	stateStopped
	stateStopFailed
)

func (s state) String() string {
	switch s {
	case stateUnstarted:
		return "Unstarted"
	case stateStarted:
		return "Started"
	case stateStarting:
		return "Starting"
	case stateStartFailed:
		return "StartFailed"
	case stateStopping:
		return "Stopping"
	case stateStopped:
		return "Stopped"
	case stateStopFailed:
		return "StopFailed"
	default:
		return fmt.Sprintf("unrecognized state: %d", s)
	}
}

// StartOnce transitions the state from Unstarted to Starting, runs fn under the write lock,
// and transitions to Started if fn returns nil or StartFailed otherwise.
// Returns an error if the service is not in the Unstarted state.
func (once *StateMachine) StartOnce(name string, fn func() error) error {
	// SAFETY: We do this compare-and-swap outside of the lock so that
	// concurrent StartOnce() calls return immediately.
	success := once.state.CompareAndSwap(int32(stateUnstarted), int32(stateStarting))

	if !success {
		return fmt.Errorf("%v has already been started once; state=%v", name, state(once.state.Load()))
	}

	once.Lock()
	defer once.Unlock()

	// Setting cap before calling startup fn in case of crits in startup
	once.SvcErrBuffer.SetCap(defaultErrorBufferCap)
	err := fn()

	if err == nil {
		success = once.state.CompareAndSwap(int32(stateStarting), int32(stateStarted))
	} else {
		success = once.state.CompareAndSwap(int32(stateStarting), int32(stateStartFailed))
	}

	if !success {
		// SAFETY: If this is reached, something must be very wrong: once.state
		// was tampered with outside of the lock.
		panic(fmt.Sprintf("%v entered unreachable state, unable to set state to started", name))
	}

	return err
}

// StopOnce acquires the write lock, transitions the state from Started to Stopping, runs fn,
// and transitions to Stopped if fn returns nil or StopFailed otherwise.
// Returns an error wrapping [ErrAlreadyStopped] if already stopped, [ErrCannotStopUnstarted]
// if unstarted, or a descriptive error for any other state.
func (once *StateMachine) StopOnce(name string, fn func() error) error {
	// SAFETY: We hold the lock here so that Stop blocks until StartOnce
	// executes. This ensures that a very fast call to Stop will wait for the
	// code to finish starting up before teardown.
	once.Lock()
	defer once.Unlock()

	success := once.state.CompareAndSwap(int32(stateStarted), int32(stateStopping))

	if !success {
		s := once.loadState()
		switch s {
		case stateStopped:
			return fmt.Errorf("%s has already been stopped: %w", name, ErrAlreadyStopped)
		case stateUnstarted:
			return fmt.Errorf("%s has not been started: %w", name, ErrCannotStopUnstarted)
		default:
			return fmt.Errorf("%v cannot be stopped from this state; state=%v", name, s)
		}
	}

	err := fn()

	if err == nil {
		success = once.state.CompareAndSwap(int32(stateStopping), int32(stateStopped))
	} else {
		success = once.state.CompareAndSwap(int32(stateStopping), int32(stateStopFailed))
	}

	if !success {
		// SAFETY: If this is reached, something must be very wrong: once.state
		// was tampered with outside of the lock.
		panic(fmt.Sprintf("%v entered unreachable state, unable to set state to stopped", name))
	}

	return err
}

// State returns the current lifecycle state name.
func (once *StateMachine) State() string {
	return once.loadState().String()
}

func (once *StateMachine) loadState() state {
	return state(once.state.Load())
}

// IfStarted holds the state read lock, runs f only if the service is Started, and returns whether f ran.
func (once *StateMachine) IfStarted(f func()) (ok bool) {
	once.RLock()
	defer once.RUnlock()

	if once.loadState() == stateStarted {
		f()
		return true
	}
	return false
}

// IfNotStopped holds the state read lock, runs f if the state is anything other than Stopped, and returns whether f ran.
func (once *StateMachine) IfNotStopped(f func()) (ok bool) {
	once.RLock()
	defer once.RUnlock()

	if once.loadState() == stateStopped {
		return false
	}
	f()
	return true
}

// Ready returns nil if the state is Started, or an error describing the current state otherwise.
func (once *StateMachine) Ready() error {
	state := once.loadState()
	if state == stateStarted {
		return nil
	}
	return &errNotStarted{state: state}
}

// Healthy returns the flushed errors from SvcErrBuffer if the state is Started,
// or an error describing the current state otherwise.
// Override this per-service with more specific implementations.
func (once *StateMachine) Healthy() error {
	state := once.loadState()
	if state == stateStarted {
		return once.SvcErrBuffer.Flush()
	}
	return &errNotStarted{state: state}
}

// ErrorBuffer joins up to a configured cap of recent errors into a single error via [errors.Join].
// This is useful to track the most recent N errors in a service and flush them as a single error.
type ErrorBuffer struct {
	// buffer is a slice of errors
	buffer []error

	// cap is the maximum number of errors that the buffer can hold.
	// Exceeding the cap results in discarding the oldest error
	cap int

	mu sync.Mutex
}

// Flush joins all buffered errors with [errors.Join] and clears the buffer.
func (eb *ErrorBuffer) Flush() (err error) {
	eb.mu.Lock()
	defer eb.mu.Unlock()
	err = errors.Join(eb.buffer...)
	eb.buffer = nil
	return
}

// Append records incoming in the buffer, discarding the oldest error if the cap is exceeded.
func (eb *ErrorBuffer) Append(incoming error) {
	eb.mu.Lock()
	defer eb.mu.Unlock()

	if len(eb.buffer) == eb.cap && eb.cap != 0 {
		eb.buffer = append(eb.buffer[1:], incoming)
		return
	}
	eb.buffer = append(eb.buffer, incoming)
}

// SetCap sets the maximum number of errors held by the buffer, truncating older entries if needed.
func (eb *ErrorBuffer) SetCap(cap int) {
	eb.mu.Lock()
	defer eb.mu.Unlock()
	if len(eb.buffer) > cap {
		eb.buffer = eb.buffer[len(eb.buffer)-cap:]
	}
	eb.cap = cap
}
