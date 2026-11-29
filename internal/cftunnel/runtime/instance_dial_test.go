package runtime

import (
	"context"
	"crypto/tls"
	"strings"
	"testing"
	"time"

	quic "github.com/quic-go/quic-go"
)

func TestNewInstanceWithDialAddress(t *testing.T) {
	t.Parallel()

	instance, err := NewInstanceWithOptions(testSession(t, "http2"), nil, HTTP2ServerOptions{
		DialAddress:      "198.51.100.10:443",
		TransportFactory: PipeHTTP2TransportFactory{},
	})
	if err != nil {
		t.Fatalf("new instance with dial address: %v", err)
	}
	if instance.HTTP2DialConfig == nil {
		t.Fatal("expected http2 dial config")
	}
	if instance.HTTP2DialConfig.Address != "198.51.100.10:443" {
		t.Fatalf("unexpected dial address: %s", instance.HTTP2DialConfig.Address)
	}
	if instance.HTTP2Server == nil {
		t.Fatal("expected http2 server")
	}
}

func TestNewInstanceWithEdgeAddressProvider(t *testing.T) {
	t.Parallel()

	instance, err := NewInstanceWithOptions(testSession(t, "http2"), nil, HTTP2ServerOptions{
		EdgeAddressProvider: StaticEdgeAddressProvider{Address: "198.51.100.20:443"},
		TransportFactory:    PipeHTTP2TransportFactory{},
	})
	if err != nil {
		t.Fatalf("new instance with edge address provider: %v", err)
	}
	if instance.HTTP2DialConfig == nil {
		t.Fatal("expected http2 dial config")
	}
	address, err := instance.HTTP2DialConfig.resolveAddress()
	if err != nil {
		t.Fatalf("resolve address: %v", err)
	}
	if address != "198.51.100.20:443" {
		t.Fatalf("unexpected resolved address: %s", address)
	}
	if instance.HTTP2Server == nil {
		t.Fatal("expected http2 server")
	}
}

func TestNewInstanceQUICRuntimeUsesDialConfig(t *testing.T) {
	t.Parallel()

	_, err := NewInstanceWithRuntimeOptions(testSession(t, "quic"), nil, InstanceOptions{
		QUIC: QUICRuntimeOptions{
			DialAddress: "not-a-udp-address",
		},
	})
	if err == nil {
		t.Fatal("expected quic dial config error")
	}
	if !strings.Contains(err.Error(), "parse quic dial address") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestNewInstanceQUICReusesPreparedResources(t *testing.T) {
	t.Parallel()
	tlsConfig, err := generateQUICServerTLSConfig()
	if err != nil {
		t.Fatal(err)
	}
	listener, err := quic.ListenAddr("127.0.0.1:0", tlsConfig, newQUICConfig(true))
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	instance, err := NewInstanceWithRuntimeOptions(testSession(t, "quic"), nil, InstanceOptions{
		QUIC: QUICRuntimeOptions{DialConfig: &QUICDialConfig{
			Address: listener.Addr().String(),
			Timeout: 5 * time.Second,
			TLSConfig: &tls.Config{
				InsecureSkipVerify: true, // Ephemeral localhost test certificate.
				NextProtos:         []string{edgeALPNQUIC},
			},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer instance.QUICRuntime.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	edge, err := listener.Accept(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer edge.CloseWithError(0, "")
	connection := instance.QUICRuntime.tunnelConn.(*RuntimeQUICConnection)
	proxy, err := connection.orchestrator.GetOriginProxy()
	if err != nil {
		t.Fatal(err)
	}
	if proxy.(*UpstreamOriginProxy).handler != instance.Prepared.OriginProxy {
		t.Error("QUIC allocated a second origin proxy and transport pool")
	}
	control := connection.controlStreamHandler.(*runtimeControlStream)
	if control.tunnelProperties != instance.UpstreamBinding.TunnelProperties {
		t.Error("QUIC allocated a second credential binding")
	}
}
