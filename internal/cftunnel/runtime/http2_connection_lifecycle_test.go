package runtime

import (
	"context"
	"net"
	"sync/atomic"
	"testing"
	"testing/synctest"
)

func TestHTTP2ConnectionReleasesCancellationAfterServe(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		var closed []*countingCloseConn
		for range 4 {
			local, peer := net.Pipe()
			_ = peer.Close()
			conn := &countingCloseConn{Conn: local}
			connection := NewRuntimeHTTP2Connection(conn, nil, nil, 0, fakeControlStreamHandler{}, nil)
			if err := connection.Serve(ctx); err != nil {
				t.Fatal(err)
			}
			if conn.closes.Load() != 1 {
				t.Fatalf("Serve did not close its transport: closes=%d", conn.closes.Load())
			}
			closed = append(closed, conn)
		}
		synctest.Wait()
		// Retrying connections share a tunnel context. Canceling it later must
		// not invoke cleanup on instances whose Serve has already returned.
		cancel()
		synctest.Wait()
		for _, conn := range closed {
			if conn.closes.Load() != 1 {
				t.Errorf("finished connection retained cancellation cleanup: closes=%d", conn.closes.Load())
			}
		}
	})
}

func TestHTTP2ConnectionCancellationClosesLiveTransport(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		local, peer := net.Pipe()
		defer peer.Close()
		connection := NewRuntimeHTTP2Connection(local, nil, nil, 0, fakeControlStreamHandler{}, nil)
		done := make(chan error, 1)
		go func() { done <- connection.Serve(ctx) }()
		synctest.Wait()
		cancel()
		synctest.Wait()
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		default:
			t.Fatal("Serve remained blocked after cancellation")
		}
	})
}

type countingCloseConn struct {
	net.Conn
	closes atomic.Int32
}

func (c *countingCloseConn) Close() error {
	c.closes.Add(1)
	return c.Conn.Close()
}
