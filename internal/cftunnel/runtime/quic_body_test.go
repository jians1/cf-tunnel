package runtime

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"sync"
	"testing"
	"time"

	quic "github.com/quic-go/quic-go"
)

func TestQUICRequestBodyCloseUnblocksReadAndAllowsResponse(t *testing.T) {
	t.Parallel()
	stream := &blockingReadQUICStream{started: make(chan struct{}), canceled: make(chan struct{})}
	safe := newRuntimeSafeStreamCloser(stream, 0, nil)
	body := &nopCloserReadWriter{readWriteReadCloser: safe}
	request, err := buildRuntimeHTTPRequest(context.Background(), &runtimeConnectRequest{
		Dest:     "https://example.com/upload",
		Type:     runtimeConnectionTypeHTTP,
		Metadata: []runtimeMetadata{{Key: "HttpMethod", Val: "POST"}, {Key: "HttpHeader:Content-Length", Val: "1024"}},
	}, &runtimeRequestServerStream{ReadWriteCloser: body})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := request.Request.Body.Read(make([]byte, 1))
		done <- err
	}()
	t.Cleanup(func() { stream.CancelRead(0) })
	select {
	case <-stream.started:
	case <-time.After(2 * time.Second):
		t.Fatal("request body read never started")
	}
	for range 2 {
		if err := request.Request.Body.Close(); err != nil {
			t.Fatal(err)
		}
	}
	select {
	case err := <-done:
		if !errors.Is(err, net.ErrClosed) {
			t.Fatalf("blocked read returned %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("closing request body did not unblock read")
	}
	if _, err := io.WriteString(body, "response after early rejection"); err != nil {
		t.Fatal(err)
	}
	if string(stream.written) != "response after early rejection" || stream.closed || stream.writeCanceled {
		t.Fatalf("closing the request body affected response writes: %+v", stream.recordingQUICStream)
	}
}

type blockingReadQUICStream struct {
	recordingQUICStream
	started  chan struct{}
	canceled chan struct{}
	once     sync.Once
}

func (s *blockingReadQUICStream) Read([]byte) (int, error) {
	close(s.started)
	<-s.canceled
	return 0, net.ErrClosed
}

func (s *blockingReadQUICStream) CancelRead(quic.StreamErrorCode) {
	s.once.Do(func() { close(s.canceled) })
}

func TestQUICBodylessRequestClosesOnlyReadSide(t *testing.T) {
	t.Parallel()
	stream := &recordingQUICStream{}
	body := &nopCloserReadWriter{readWriteReadCloser: newRuntimeSafeStreamCloser(stream, 0, nil)}
	request, err := buildRuntimeHTTPRequest(context.Background(), &runtimeConnectRequest{
		Dest: "https://example.com/", Type: runtimeConnectionTypeHTTP,
	}, &runtimeRequestServerStream{ReadWriteCloser: body})
	if err != nil {
		t.Fatal(err)
	}
	if request.Request.Body != http.NoBody || !stream.readCanceled || stream.closed || stream.writeCanceled {
		t.Fatalf("bodyless request did not release only the read side: %+v", stream)
	}
}

func TestQUICRequestRejectsInvalidContentLength(t *testing.T) {
	t.Parallel()
	for _, value := range []string{"-1", "invalid", "9223372036854775808"} {
		stream := &fragmentedRequestStream{}
		_, err := buildRuntimeHTTPRequest(context.Background(), &runtimeConnectRequest{
			Dest: "https://example.com/", Type: runtimeConnectionTypeHTTP,
			Metadata: []runtimeMetadata{{Key: "HttpHeader:Content-Length", Val: value}},
		}, &runtimeRequestServerStream{ReadWriteCloser: stream})
		if err == nil {
			t.Fatalf("accepted invalid content-length %q", value)
		}
	}
}
