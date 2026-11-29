package runtime

import (
	"bytes"
	"context"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"testing"
	"time"

	quic "github.com/quic-go/quic-go"
	capnp "zombiezen.com/go/capnproto2"
)

func TestQUICTransportTCPOriginEOFDeliversCompleteResponse(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	deadline, _ := ctx.Deadline()

	origin, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer origin.Close()
	payload := bytes.Repeat([]byte("origin response"), 8192)
	originDone := make(chan error, 1)
	go func() {
		conn, err := origin.Accept()
		if err != nil {
			originDone <- err
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(deadline)
		_, err = conn.Write(payload)
		originDone <- err
	}()

	tlsConfig, err := generateQUICServerTLSConfig()
	if err != nil {
		t.Fatal(err)
	}
	listener, err := quic.ListenAddr("127.0.0.1:0", tlsConfig, newQUICConfig(true))
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	connector, err := quic.DialAddr(ctx, listener.Addr().String(), &tls.Config{
		InsecureSkipVerify: true, // Only the ephemeral localhost test certificate.
		NextProtos:         []string{edgeALPNQUIC},
	}, newQUICConfig(true))
	if err != nil {
		t.Fatal(err)
	}
	defer connector.CloseWithError(0, "")
	edge, err := listener.Accept(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer edge.CloseWithError(0, "")
	stream, err := edge.OpenStreamSync(ctx)
	if err != nil {
		t.Fatal(err)
	}
	_ = stream.SetDeadline(deadline)
	request := runtimeConnectRequest{Dest: origin.Addr().String(), Type: runtimeConnectionTypeTCP}
	msg, err := request.ToPogs()
	if err != nil {
		t.Fatal(err)
	}
	if err := writeDataStreamPreamble(stream); err != nil {
		t.Fatal(err)
	}
	if err := capnp.NewEncoder(stream).Encode(msg); err != nil {
		t.Fatal(err)
	}
	incoming, err := connector.AcceptStream(ctx)
	if err != nil {
		t.Fatal(err)
	}
	orchestrator, err := NewUpstreamOrchestrator(NewUpstreamOriginProxy(http.NotFoundHandler()), testSession(t, "quic"))
	if err != nil {
		t.Fatal(err)
	}
	logger := newTestZeroLogger()
	runtime := RuntimeQUICConnection{orchestrator: orchestrator, logger: &logger}
	done := make(chan struct{})
	go func() {
		defer close(done)
		runtime.runStream(incoming)
	}()
	t.Cleanup(func() {
		_ = connector.CloseWithError(0, "")
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Error("TCP request handler did not stop")
		}
	})

	// Leave the edge's send side open: origin EOF must release the pending
	// request read while the response drains to a normal FIN, without RESET.
	if _, err := determineProtocol(stream); err != nil {
		t.Fatal(err)
	}
	if _, err := readVersion(stream); err != nil {
		t.Fatal(err)
	}
	responseMsg, err := capnp.NewDecoder(stream).Decode()
	if err != nil {
		t.Fatal(err)
	}
	var response runtimeConnectResponse
	if err := response.FromPogs(responseMsg); err != nil || response.Error != "" {
		t.Fatalf("connect response: %+v, error=%v", response, err)
	}
	got, err := io.ReadAll(stream)
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("response interrupted: got %d/%d bytes, error=%v", len(got), len(payload), err)
	}
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("TCP request handler remained blocked after origin EOF")
	}
	select {
	case err := <-originDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("origin did not finish")
	}
}
