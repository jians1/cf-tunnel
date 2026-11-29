package runtime

import (
	"context"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	quicgo "github.com/quic-go/quic-go"
)

func TestRuntimeSafeStreamCloserCancelsReadAndClosesWrite(t *testing.T) {
	t.Parallel()

	stream := &recordingQUICStream{ctx: context.Background()}
	logger := newTestZeroLogger()
	closer := newRuntimeSafeStreamCloser(stream, time.Second, &logger)

	if err := closer.Close(); err != nil {
		t.Fatalf("close safe stream: %v", err)
	}
	if !stream.readCanceled {
		t.Fatal("expected read side to be canceled")
	}
	if !stream.closed {
		t.Fatal("expected write side to be closed")
	}
	if stream.writeDeadline.IsZero() {
		t.Fatal("expected close to force a write deadline")
	}
}

func TestRuntimeSafeStreamCloserSetsWriteDeadline(t *testing.T) {
	t.Parallel()

	stream := &recordingQUICStream{ctx: context.Background()}
	logger := newTestZeroLogger()
	closer := newRuntimeSafeStreamCloser(stream, time.Second, &logger)

	n, err := closer.Write([]byte("hello"))
	if err != nil {
		t.Fatalf("write safe stream: %v", err)
	}
	if n != 5 {
		t.Fatalf("unexpected bytes written: got %d", n)
	}
	if stream.writeDeadline.IsZero() {
		t.Fatal("expected write deadline")
	}
}

func TestRuntimeSafeStreamCloserClassifiesOnlyLocalReadCancellation(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name string
		err  error
	}{
		{"local normal cancellation", &quicgo.StreamError{ErrorCode: 0}},
		{"remote normal cancellation", &quicgo.StreamError{Remote: true, ErrorCode: 0}},
		{"local failure", &quicgo.StreamError{ErrorCode: 1}},
		{"remote failure", &quicgo.StreamError{Remote: true, ErrorCode: 1}},
		{"EOF", io.EOF},
		{"timeout", context.DeadlineExceeded},
	} {
		t.Run(test.name, func(t *testing.T) {
			stream := &errorQUICStream{err: test.err}
			closer := newRuntimeSafeStreamCloser(stream, 0, nil)
			want := test.err
			if test.name == "local normal cancellation" {
				want = net.ErrClosed
			}
			buf := make([]byte, 4)
			n, err := closer.Read(buf)
			if n != 4 || string(buf) != "data" || !errors.Is(err, want) {
				t.Fatalf("Read = %q, %v; want data, %v", buf[:n], err, want)
			}
			// A canceled write is still a transfer failure, even with code 0.
			if _, err := closer.Write([]byte("response")); err != test.err {
				t.Fatalf("Write lost its error: got %v, want %v", err, test.err)
			}
		})
	}
}

type errorQUICStream struct {
	recordingQUICStream
	err error
}

func (s *errorQUICStream) Read(p []byte) (int, error) {
	return copy(p, "data"), s.err
}

func (s *errorQUICStream) Write([]byte) (int, error) { return 0, s.err }

type recordingQUICStream struct {
	ctx           context.Context
	written       []byte
	closed        bool
	readCanceled  bool
	writeCanceled bool
	readDeadline  time.Time
	writeDeadline time.Time
	deadline      time.Time
}

func (s *recordingQUICStream) StreamID() quicgo.StreamID { return 0 }

func (s *recordingQUICStream) Read([]byte) (int, error) { return 0, nil }

func (s *recordingQUICStream) Write(p []byte) (int, error) {
	s.written = append(s.written, p...)
	return len(p), nil
}

func (s *recordingQUICStream) Close() error {
	s.closed = true
	return nil
}

func (s *recordingQUICStream) CancelRead(quicgo.StreamErrorCode) {
	s.readCanceled = true
}

func (s *recordingQUICStream) CancelWrite(quicgo.StreamErrorCode) {
	s.writeCanceled = true
}

func (s *recordingQUICStream) Context() context.Context {
	if s.ctx == nil {
		return context.Background()
	}
	return s.ctx
}

func (s *recordingQUICStream) SetReadDeadline(t time.Time) error {
	s.readDeadline = t
	return nil
}

func (s *recordingQUICStream) SetWriteDeadline(t time.Time) error {
	s.writeDeadline = t
	return nil
}

func (s *recordingQUICStream) SetDeadline(t time.Time) error {
	s.deadline = t
	return nil
}
