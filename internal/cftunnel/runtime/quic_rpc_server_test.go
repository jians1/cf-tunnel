package runtime

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"

	capnp "zombiezen.com/go/capnproto2"
)

func TestQUICConnectRequestWithFragmentedPreamble(t *testing.T) {
	t.Parallel()
	request := runtimeConnectRequest{Dest: "https://example.com/upload", Type: runtimeConnectionTypeHTTP}
	message, err := request.ToPogs()
	if err != nil {
		t.Fatal(err)
	}
	var wire bytes.Buffer
	if err := writeDataStreamPreamble(&wire); err != nil {
		t.Fatal(err)
	}
	if err := capnp.NewEncoder(&wire).Encode(message); err != nil {
		t.Fatal(err)
	}
	wire.WriteString("request body")
	reader := iotest.OneByteReader(&wire)
	if signature, err := determineProtocol(reader); err != nil || signature != dataStreamProtocolSignature {
		t.Fatalf("signature = %v, error = %v", signature, err)
	}
	stream := &runtimeRequestServerStream{ReadWriteCloser: &fragmentedRequestStream{Reader: reader}}
	decoded, err := stream.ReadConnectRequestData()
	if err != nil {
		t.Fatalf("decode fragmented request: %v", err)
	}
	if decoded.Dest != request.Dest || decoded.Type != request.Type {
		t.Fatalf("unexpected request: %+v", decoded)
	}
	body, err := io.ReadAll(stream)
	if err != nil || string(body) != "request body" {
		t.Fatalf("body = %q, error = %v", body, err)
	}
}

func TestQUICReadVersionRejectsTruncation(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		wire string
		want error
	}{{"", io.EOF}, {"0", io.ErrUnexpectedEOF}} {
		version, err := readVersion(strings.NewReader(test.wire))
		if version != "" || !errors.Is(err, test.want) {
			t.Fatalf("readVersion(%q) = %q, %v; want %v", test.wire, version, err, test.want)
		}
	}
}

type fragmentedRequestStream struct{ io.Reader }

func (*fragmentedRequestStream) Write(p []byte) (int, error) { return len(p), nil }
func (*fragmentedRequestStream) Close() error                { return nil }
