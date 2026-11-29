package runtime

import (
	"fmt"
	"io"
	"sync/atomic"
)

type ControlStreamError struct{ Cause error }

func (e *ControlStreamError) Error() string {
	return fmt.Sprintf("control stream encountered a failure while serving: %v", e.Cause)
}

func (e *ControlStreamError) Unwrap() error { return e.Cause }

type StreamListenerError struct{ Cause error }

func (e *StreamListenerError) Error() string {
	return fmt.Sprintf("accept stream listener encountered a failure while serving: %v", e.Cause)
}

func (e *StreamListenerError) Unwrap() error { return e.Cause }

type DatagramManagerError struct{ Cause error }

func (e *DatagramManagerError) Error() string {
	return fmt.Sprintf("datagram manager encountered a failure while serving: %v", e.Cause)
}

func (e *DatagramManagerError) Unwrap() error { return e.Cause }

type readWriteReadCloser interface {
	io.ReadWriteCloser
	CloseRead() error
}

// Request.Body.Close must unblock Read without closing the response's write
// side on the same bidirectional QUIC stream.
type nopCloserReadWriter struct {
	readWriteReadCloser
	closed atomic.Bool
}

func (rw *nopCloserReadWriter) Close() error {
	if rw.closed.Swap(true) {
		return nil
	}
	return rw.CloseRead()
}
