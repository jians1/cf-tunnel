package runtime

import (
	"context"
	"errors"
	"io"
	"testing"
	"time"

	quic "github.com/quic-go/quic-go"
)

func TestQUICConnectionPreservesRegistrationFailureAndGracefulExit(t *testing.T) {
	t.Parallel()
	cause := &runtimeRegistrationError{cause: errors.New("invalid tunnel secret")}
	for _, test := range []struct {
		name string
		err  error
	}{{"registration failure", cause}, {"graceful unregister", nil}} {
		t.Run(test.name, func(t *testing.T) {
			conn := &lifecycleQUICConnection{}
			runtime := &RuntimeQUICConnection{
				conn: conn, connOptions: &runtimeConnectionOptionsSnapshot{},
				controlStreamHandler: lifecycleControlStream{result: test.err},
				datagramHandler:      newNoopDatagramSessionHandler(),
			}
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			err := runtime.Serve(ctx)
			if !errors.Is(err, test.err) {
				t.Fatalf("Serve = %v, want %v", err, test.err)
			}
			if test.err != nil {
				var controlErr *ControlStreamError
				if !errors.As(err, &controlErr) {
					t.Fatalf("lost control stream phase: %v", err)
				}
			}
			if !conn.closed {
				t.Fatal("connection was not closed")
			}
		})
	}
}

func TestQUICConnectionClosesWhenControlStreamCannotOpen(t *testing.T) {
	t.Parallel()
	cause := errors.New("connection lost")
	conn := &lifecycleQUICConnection{openErr: cause}
	runtime := &RuntimeQUICConnection{conn: conn}
	if err := runtime.Serve(context.Background()); !errors.Is(err, cause) {
		t.Fatalf("lost open stream error: %v", err)
	}
	if !conn.closed {
		t.Fatal("failed startup leaked the connection")
	}
}

func TestQUICConnectionParentCancellation(t *testing.T) {
	t.Parallel()
	conn := &lifecycleQUICConnection{}
	runtime := &RuntimeQUICConnection{
		conn: conn, connOptions: &runtimeConnectionOptionsSnapshot{},
		controlStreamHandler: lifecycleControlStream{wait: true},
		datagramHandler:      newNoopDatagramSessionHandler(),
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := runtime.Serve(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("lost parent cancellation: %v", err)
	}
}

type lifecycleQUICConnection struct {
	openErr error
	closed  bool
}

func (c *lifecycleQUICConnection) OpenStream() (*quic.Stream, error) { return nil, c.openErr }
func (*lifecycleQUICConnection) AcceptStream(ctx context.Context) (*quic.Stream, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}
func (c *lifecycleQUICConnection) CloseWithError(quic.ApplicationErrorCode, string) error {
	c.closed = true
	return nil
}

type lifecycleControlStream struct {
	result error
	wait   bool
}

func (c lifecycleControlStream) ServeControlStream(ctx context.Context, _ io.ReadWriteCloser, _ *runtimeConnectionOptions, _ TunnelConfigJSONGetter) error {
	if c.wait {
		<-ctx.Done()
		return ctx.Err()
	}
	return c.result
}
func (lifecycleControlStream) IsStopped() bool { return false }
