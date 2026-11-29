package runtime

import (
	"context"
	"io"
	"math"
	"net"
	"testing"
	"time"

	"golang.org/x/net/http2"
)

func TestHTTP2AdvertisesFullConcurrentStreamLimit(t *testing.T) {
	t.Parallel()
	serverConn, edgeConn := net.Pipe()
	connection := NewRuntimeHTTP2Connection(serverConn, nil, nil, 0, fakeControlStreamHandler{}, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	done := make(chan error, 1)
	go func() { done <- connection.Serve(ctx) }()
	t.Cleanup(func() {
		cancel()
		_ = edgeConn.Close()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("HTTP/2 server did not stop")
		}
	})
	deadline, _ := ctx.Deadline()
	if err := edgeConn.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	written := make(chan error, 1)
	go func() {
		_, err := io.WriteString(edgeConn, http2.ClientPreface)
		written <- err
	}()
	frame, err := http2.NewFramer(edgeConn, edgeConn).ReadFrame()
	if err != nil {
		t.Fatal(err)
	}
	settings, ok := frame.(*http2.SettingsFrame)
	if !ok {
		t.Fatalf("first frame is %T, want SETTINGS", frame)
	}
	limit, ok := settings.Value(http2.SettingMaxConcurrentStreams)
	if !ok || limit != math.MaxInt32 {
		t.Fatalf("advertised concurrent stream limit = %d, present=%v", limit, ok)
	}
	if err := <-written; err != nil {
		t.Fatal(err)
	}
}
