package runtime

import (
	"bytes"
	"context"
	"crypto/tls"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"testing"
	"time"

	quic "github.com/quic-go/quic-go"
	capnp "zombiezen.com/go/capnproto2"
)

// Exercise the actual quic-go transport and the project's origin proxy. Large
// payloads cross multiple stream reads, including the WebSocket upgrade path.
func TestQUICTransportProxiesHTTPAndWebSocket(t *testing.T) {
	t.Parallel()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ws" {
			conn, rw, err := w.(http.Hijacker).Hijack()
			if err != nil {
				return
			}
			defer conn.Close()
			_, _ = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n")
			_ = rw.Flush()
			_, _ = io.Copy(conn, rw)
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		_, _ = w.Write(body)
	}))
	defer origin.Close()
	payload := bytes.Repeat([]byte("fragmented tunnel payload\x00"), 8192)
	for _, test := range []struct {
		name   string
		path   string
		method string
		typeID runtimeConnectionType
		status string
	}{{"http", "/upload", "POST", runtimeConnectionTypeHTTP, "200"}, {"chunked", "/upload", "POST", runtimeConnectionTypeHTTP, "200"}, {"websocket", "/ws", "GET", runtimeConnectionTypeWebsocket, "101"}} {
		t.Run(test.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			serverTLS, err := generateQUICServerTLSConfig()
			if err != nil {
				t.Fatal(err)
			}
			listener, err := quic.ListenAddr("127.0.0.1:0", serverTLS, newQUICConfig(true))
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			logger := newTestZeroLogger()
			conn, err := dialQUIC(ctx, newQUICConfig(true), &tls.Config{
				InsecureSkipVerify: true, // Only the ephemeral localhost test certificate.
				NextProtos:         []string{edgeALPNQUIC},
			}, netip.MustParseAddrPort(listener.Addr().String()), nil, 0, &logger, quicDialOpts{skipPortReuse: true})
			if err != nil {
				t.Fatal(err)
			}
			defer conn.CloseWithError(0, "")
			edge, err := listener.Accept(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer edge.CloseWithError(0, "")
			session := testSession(t, "quic")
			session.Origin.URL = origin.URL
			session.Origin.WebsocketUpgradeMode = test.typeID == runtimeConnectionTypeWebsocket
			prepared, err := PrepareRuntime(session)
			if err != nil {
				t.Fatal(err)
			}
			orchestrator, err := NewUpstreamOrchestrator(NewUpstreamOriginProxy(prepared.OriginProxy), session)
			if err != nil {
				t.Fatal(err)
			}
			runtime := &RuntimeQUICConnection{orchestrator: orchestrator, logger: &logger, rpcTimeout: time.Second}
			done := make(chan error, 1)
			go func() {
				stream, err := conn.AcceptStream(ctx)
				if err == nil {
					runtime.runStream(stream)
				}
				done <- err
			}()
			t.Cleanup(func() {
				cancel()
				_ = conn.CloseWithError(0, "")
				select {
				case err := <-done:
					if err != nil {
						t.Errorf("connector accept: %v", err)
					}
				case <-time.After(2 * time.Second):
					t.Error("request handler did not stop")
				}
			})
			stream, err := edge.OpenStreamSync(ctx)
			if err != nil {
				t.Fatal(err)
			}
			deadline, _ := ctx.Deadline()
			_ = stream.SetDeadline(deadline)
			request := runtimeConnectRequest{
				Dest: "https://public.example" + test.path, Type: test.typeID,
				Metadata: []runtimeMetadata{{Key: "HttpMethod", Val: test.method}},
			}
			if test.name == "http" {
				request.Metadata = append(request.Metadata, runtimeMetadata{Key: "HttpHeader:Content-Length", Val: strconv.Itoa(len(payload))})
			} else if test.name == "chunked" {
				request.Metadata = append(request.Metadata, runtimeMetadata{Key: "HttpHeader:Transfer-Encoding", Val: "chunked"})
			}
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
			if _, err := stream.Write(payload); err != nil {
				t.Fatal(err)
			}
			// A fixed-length HTTP body must complete without waiting for QUIC
			// FIN. Chunked uploads and the WebSocket echo use EOF to finish.
			if test.name != "http" {
				if err := stream.Close(); err != nil {
					t.Fatal(err)
				}
			}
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
			status := ""
			for _, metadata := range response.Metadata {
				if metadata.Key == quicHTTPStatusKey {
					status = metadata.Val
				}
			}
			if status != test.status {
				t.Fatalf("status=%s, want %s", status, test.status)
			}
			got, err := io.ReadAll(stream)
			if err != nil || !bytes.Equal(got, payload) {
				t.Fatalf("payload mismatch: got=%d bytes, want=%d, error=%v", len(got), len(payload), err)
			}
		})
	}
}
