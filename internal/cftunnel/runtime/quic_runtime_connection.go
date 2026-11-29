package runtime

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/quic-go/quic-go"
	"github.com/rs/zerolog"
	"golang.org/x/sync/errgroup"
)

const (
	quicHTTPHeaderKey     = "HttpHeader"
	quicHTTPStatusKey     = "HttpStatus"
	quicMetadataFlowIDKey = "FlowID"
)

var errControlStreamComplete = errors.New("control stream completed")

type runtimeQUICConnection interface {
	OpenStream() (*quic.Stream, error)
	AcceptStream(context.Context) (*quic.Stream, error)
	CloseWithError(quic.ApplicationErrorCode, string) error
}

type RuntimeQUICConnection struct {
	conn                 runtimeQUICConnection
	logger               *zerolog.Logger
	orchestrator         *UpstreamOrchestrator
	datagramHandler      noOpSessionManager
	controlStreamHandler ControlStreamHandler
	connOptions          *runtimeConnectionOptionsSnapshot
	connIndex            uint8
	rpcTimeout           time.Duration
	streamWriteTimeout   time.Duration
	gracePeriod          time.Duration
}

type noOpSessionManager interface {
	Serve(context.Context) error
	runtimeSessionManager
}

func NewRuntimeQUICConnection(
	conn runtimeQUICConnection,
	orchestrator *UpstreamOrchestrator,
	datagramHandler noOpSessionManager,
	controlStreamHandler ControlStreamHandler,
	connOptions *runtimeConnectionOptionsSnapshot,
	connIndex uint8,
	rpcTimeout time.Duration,
	streamWriteTimeout time.Duration,
	gracePeriod time.Duration,
	logger *zerolog.Logger,
) *RuntimeQUICConnection {
	return &RuntimeQUICConnection{
		conn:                 conn,
		logger:               logger,
		orchestrator:         orchestrator,
		datagramHandler:      datagramHandler,
		controlStreamHandler: controlStreamHandler,
		connOptions:          connOptions,
		connIndex:            connIndex,
		rpcTimeout:           rpcTimeout,
		streamWriteTimeout:   streamWriteTimeout,
		gracePeriod:          gracePeriod,
	}
}

func (q *RuntimeQUICConnection) Serve(ctx context.Context) error {
	defer q.Close()
	controlStream, err := q.conn.OpenStream()
	if err != nil {
		return &ControlStreamError{Cause: fmt.Errorf("failed to open a registration control stream: %w", err)}
	}

	errGroup, groupCtx := errgroup.WithContext(ctx)

	errGroup.Go(func() error {
		if err := q.controlStreamHandler.ServeControlStream(groupCtx, controlStream, q.connOptions.ConnectionOptions(), q.orchestrator); err != nil {
			return &ControlStreamError{Cause: err}
		}
		if q.gracePeriod > 0 {
			timer := time.NewTimer(q.gracePeriod)
			defer timer.Stop()
			select {
			case <-groupCtx.Done():
			case <-timer.C:
			}
		}
		// Cancel sibling services, then translate this private signal to success.
		return errControlStreamComplete
	})
	errGroup.Go(func() error {
		err := q.acceptStream(groupCtx)
		if err == nil {
			err = errors.New("stream listener exited unexpectedly")
		}
		return &StreamListenerError{Cause: err}
	})
	errGroup.Go(func() error {
		err := q.datagramHandler.Serve(groupCtx)
		if err == nil {
			err = errors.New("datagram handler exited unexpectedly")
		}
		return &DatagramManagerError{Cause: err}
	})
	err = errGroup.Wait()
	if ctx.Err() != nil {
		return &ControlStreamError{Cause: ctx.Err()}
	}
	if err == errControlStreamComplete {
		return nil
	}
	return err
}

func (q *RuntimeQUICConnection) Close() {
	_ = q.conn.CloseWithError(0, "")
}

func (q *RuntimeQUICConnection) acceptStream(ctx context.Context) error {
	for {
		quicStream, err := q.conn.AcceptStream(ctx)
		if err != nil {
			if errors.Is(err, context.Canceled) || q.controlStreamHandler.IsStopped() {
				return nil
			}
			return fmt.Errorf("failed to accept QUIC stream: %w", err)
		}
		go q.runStream(quicStream)
	}
}

func (q *RuntimeQUICConnection) runStream(quicStream *quic.Stream) {
	ctx := quicStream.Context()
	stream := newRuntimeSafeStreamCloser(quicStream, q.streamWriteTimeout, q.logger)
	defer stream.Close()
	noCloseStream := &nopCloserReadWriter{readWriteReadCloser: stream}
	ss := newRuntimeCloudflaredServer(q.handleDataStream, q.datagramHandler, q, q.rpcTimeout)
	if err := ss.Serve(ctx, noCloseStream); err != nil {
		quicStream.CancelWrite(0)
	}
}

func (q *RuntimeQUICConnection) handleDataStream(ctx context.Context, stream *runtimeRequestServerStream) error {
	request, err := stream.ReadConnectRequestData()
	if err != nil {
		return err
	}
	if err, connectResponseSent := q.dispatchRequest(ctx, stream, request); err != nil {
		if connectResponseSent {
			return err
		}
		var metadata []runtimeMetadata
		if errors.Is(err, errTooManyActiveFlows) {
			metadata = append(metadata, runtimeErrorFlowConnectRateLimitedMetadata)
		}
		if writeRespErr := stream.WriteConnectResponseData(err, metadata...); writeRespErr != nil {
			return writeRespErr
		}
	}
	return nil
}

func (q *RuntimeQUICConnection) dispatchRequest(ctx context.Context, stream *runtimeRequestServerStream, request *runtimeConnectRequest) (err error, connectResponseSent bool) {
	originProxy, err := q.orchestrator.GetOriginProxy()
	if err != nil {
		return err, false
	}

	switch request.Type {
	case runtimeConnectionTypeHTTP, runtimeConnectionTypeWebsocket:
		tracedReq, err := buildRuntimeHTTPRequest(ctx, request, stream)
		if err != nil {
			return err, false
		}
		w := newRuntimeHTTPResponseAdapter(stream)
		return originProxy.ProxyHTTP(&w, tracedReq, request.Type == runtimeConnectionTypeWebsocket), w.connectResponseSent
	case runtimeConnectionTypeTCP:
		rwa := &runtimeStreamReadWriteAcker{runtimeRequestServerStream: stream}
		metadata := request.MetadataMap()
		return originProxy.ProxyTCP(ctx, rwa, &TCPRequest{
			Dest:      request.Dest,
			FlowID:    metadata[quicMetadataFlowIDKey],
			ConnIndex: q.connIndex,
		}), rwa.connectResponseSent
	default:
		return fmt.Errorf("unsupported error type: %s", request.Type), false
	}
}

func (q *RuntimeQUICConnection) UpdateConfiguration(ctx context.Context, version int32, config []byte) *runtimeUpdateConfigurationResponse {
	return q.orchestrator.UpdateConfig(version, config)
}

type runtimeStreamReadWriteAcker struct {
	*runtimeRequestServerStream
	connectResponseSent bool
}

func (s *runtimeStreamReadWriteAcker) AckConnection(string) error {
	s.connectResponseSent = true
	return s.WriteConnectResponseData(nil)
}

type runtimeHTTPResponseAdapter struct {
	*runtimeRequestServerStream
	headers             http.Header
	connectResponseSent bool
}

func newRuntimeHTTPResponseAdapter(s *runtimeRequestServerStream) runtimeHTTPResponseAdapter {
	return runtimeHTTPResponseAdapter{runtimeRequestServerStream: s, headers: make(http.Header)}
}

func (hrw *runtimeHTTPResponseAdapter) AddTrailer(string, string) {}

func (hrw *runtimeHTTPResponseAdapter) WriteRespHeaders(status int, header http.Header) error {
	metadata := make([]runtimeMetadata, 0)
	metadata = append(metadata, runtimeMetadata{Key: quicHTTPStatusKey, Val: strconv.Itoa(status)})
	for k, vv := range header {
		for _, v := range vv {
			httpHeaderKey := fmt.Sprintf("%s:%s", quicHTTPHeaderKey, k)
			metadata = append(metadata, runtimeMetadata{Key: httpHeaderKey, Val: v})
		}
	}
	return hrw.WriteConnectResponseData(nil, metadata...)
}

func (hrw *runtimeHTTPResponseAdapter) Write(p []byte) (int, error) {
	if !hrw.connectResponseSent {
		_ = hrw.WriteRespHeaders(http.StatusOK, hrw.headers)
	}
	return hrw.runtimeRequestServerStream.Write(p)
}

func (hrw *runtimeHTTPResponseAdapter) Header() http.Header { return hrw.headers }
func (hrw *runtimeHTTPResponseAdapter) Flush()              {}
func (hrw *runtimeHTTPResponseAdapter) WriteHeader(status int) {
	_ = hrw.WriteRespHeaders(status, hrw.headers)
}

func (hrw *runtimeHTTPResponseAdapter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	conn := &hijackedResponseConn{ReadWriteCloser: hrw.ReadWriteCloser}
	return conn, newHijackedReadWriter(hrw.ReadWriteCloser), nil
}

func (hrw *runtimeHTTPResponseAdapter) WriteConnectResponseData(respErr error, metadata ...runtimeMetadata) error {
	hrw.connectResponseSent = true
	return hrw.runtimeRequestServerStream.WriteConnectResponseData(respErr, metadata...)
}

func buildRuntimeHTTPRequest(ctx context.Context, request *runtimeConnectRequest, stream *runtimeRequestServerStream) (*TracedRequest, error) {
	req, err := http.NewRequestWithContext(ctx, request.MetadataMap()["HttpMethod"], request.Dest, stream)
	if err != nil {
		return nil, err
	}
	for _, metadata := range request.Metadata {
		if strings.HasPrefix(metadata.Key, quicHTTPHeaderKey+":") {
			req.Header.Add(strings.TrimPrefix(metadata.Key, quicHTTPHeaderKey+":"), metadata.Val)
		}
	}
	// ReverseProxy interprets ContentLength == 0 as an absent request body.
	// Populate framing from edge metadata before passing the request to it.
	if value := req.Header.Get("Content-Length"); value != "" {
		length, err := strconv.ParseInt(value, 10, 64)
		if err != nil || length < 0 {
			return nil, fmt.Errorf("invalid content-length %q", value)
		}
		req.ContentLength = length
	}
	for _, value := range req.Header.Values("Transfer-Encoding") {
		for _, encoding := range strings.Split(value, ",") {
			if strings.EqualFold(strings.TrimSpace(encoding), "chunked") {
				req.ContentLength = -1
				req.TransferEncoding = []string{"chunked"}
			}
		}
	}
	if request.Type != runtimeConnectionTypeWebsocket && req.ContentLength == 0 {
		if err := req.Body.Close(); err != nil {
			return nil, fmt.Errorf("close bodyless request stream: %w", err)
		}
		req.Body = http.NoBody
	} else if request.Type != runtimeConnectionTypeWebsocket && req.ContentLength > 0 {
		// HTTP framing ends at Content-Length, even if the peer keeps its QUIC
		// send side open. Keep Close connected to the original stream.
		req.Body = &limitedRequestBody{Reader: io.LimitReader(req.Body, req.ContentLength), Closer: req.Body}
	}
	if req.Host == "" && req.URL != nil {
		req.Host = req.URL.Host
	}
	return NewTracedRequest(req), nil
}

type limitedRequestBody struct {
	io.Reader
	io.Closer
}
