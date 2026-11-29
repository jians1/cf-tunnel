package runtime

import (
	"errors"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"

	quicgo "github.com/quic-go/quic-go"
	"github.com/rs/zerolog"
)

var quicIdleTimeoutError = quicgo.IdleTimeoutError{}

// Keep the stream operations we use separate from quic-go's concrete Stream
// type so stream shutdown can be exercised without a network connection.
type runtimeQUICStream interface {
	io.ReadWriteCloser
	CancelRead(quicgo.StreamErrorCode)
	CancelWrite(quicgo.StreamErrorCode)
	SetWriteDeadline(time.Time) error
	SetDeadline(time.Time) error
}

type runtimeSafeStreamCloser struct {
	lock         sync.Mutex
	stream       runtimeQUICStream
	writeTimeout time.Duration
	log          *zerolog.Logger
	closing      atomic.Bool
}

func newRuntimeSafeStreamCloser(stream runtimeQUICStream, writeTimeout time.Duration, log *zerolog.Logger) *runtimeSafeStreamCloser {
	return &runtimeSafeStreamCloser{
		stream:       stream,
		writeTimeout: writeTimeout,
		log:          log,
	}
}

func (s *runtimeSafeStreamCloser) Read(p []byte) (int, error) {
	n, err := s.stream.Read(p)
	var streamErr *quicgo.StreamError
	if errors.As(err, &streamErr) && !streamErr.Remote && streamErr.ErrorCode == 0 {
		// CloseRead uses CancelRead(0) to unblock a pending read. Report normal
		// closure so TCP cleanup does not reset the still-draining response.
		return n, net.ErrClosed
	}
	return n, err
}

func (s *runtimeSafeStreamCloser) Write(p []byte) (int, error) {
	s.lock.Lock()
	defer s.lock.Unlock()
	if s.writeTimeout > 0 {
		if err := s.stream.SetWriteDeadline(time.Now().Add(s.writeTimeout)); err != nil && s.log != nil {
			s.log.Err(err).Msg("error setting write deadline for QUIC stream")
		}
	}
	n, err := s.stream.Write(p)
	if err != nil {
		s.handleWriteError(err)
	}
	return n, err
}

func (s *runtimeSafeStreamCloser) handleWriteError(err error) {
	if s.closing.Load() {
		return
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		if s.log != nil && !errors.Is(netErr, &quicIdleTimeoutError) {
			s.log.Error().Err(netErr).Msg("closing QUIC stream due to timeout while writing")
		}
		s.stream.CancelWrite(0)
	}
}

func (s *runtimeSafeStreamCloser) Close() error {
	s.closing.Store(true)
	_ = s.stream.SetWriteDeadline(time.Now())

	s.lock.Lock()
	defer s.lock.Unlock()

	s.stream.CancelRead(0)
	return s.stream.Close()
}

func (s *runtimeSafeStreamCloser) CloseWrite() error {
	s.lock.Lock()
	defer s.lock.Unlock()
	return s.stream.Close()
}

func (s *runtimeSafeStreamCloser) CloseRead() error {
	s.stream.CancelRead(0)
	return nil
}

func (s *runtimeSafeStreamCloser) SetDeadline(deadline time.Time) error {
	return s.stream.SetDeadline(deadline)
}
