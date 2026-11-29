package origin

import (
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/jians1/cf-tunnel/internal/cftunnel/protocol"
)

const proxyCopyBufferSize = 32 * 1024

var copyBufferPool = sync.Pool{
	New: func() any {
		return make([]byte, proxyCopyBufferSize)
	},
}

// HTTP responses and WebSocket copies borrow buffers only while copying.
// sync.Pool can release unused buffers during garbage collection.
type proxyCopyBufferPool struct{}

func (proxyCopyBufferPool) Get() []byte  { return getProxyCopyBuffer() }
func (proxyCopyBufferPool) Put(b []byte) { putProxyCopyBuffer(b) }

type Proxy struct {
	target    Target
	transport *http.Transport
	proxy     *httputil.ReverseProxy
}

func NewProxy(target Target) *Proxy {
	transport := newTransport(target)
	rewrite := func(req *httputil.ProxyRequest) {
		rewriteRequest(req.Out, target)
		applyForwardedClientIPHeaders(req.Out, req.In)
	}

	return &Proxy{
		target:    target,
		transport: transport,
		proxy: &httputil.ReverseProxy{
			Rewrite:    rewrite,
			Transport:  transport,
			BufferPool: proxyCopyBufferPool{},
		},
	}
}

func (p *Proxy) Handler() http.Handler {
	return http.HandlerFunc(p.ServeHTTP)
}

func (p *Proxy) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	if p.target.WebsocketUpgradeMode && isWebsocketUpgrade(req) {
		p.proxyWebsocket(w, req)
		return
	}
	p.proxy.ServeHTTP(w, req)
}

func (p *Proxy) proxyWebsocket(w http.ResponseWriter, req *http.Request) {
	outReq := req.Clone(req.Context())
	outReq.Body = req.Body
	rewriteRequest(outReq, p.target)

	resp, err := p.transport.RoundTrip(outReq)
	if err != nil {
		http.Error(w, "websocket origin unavailable", http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()

	backConn, ok := resp.Body.(io.ReadWriteCloser)
	if resp.StatusCode == http.StatusSwitchingProtocols && !ok {
		http.Error(w, "websocket origin response body is not writable", http.StatusBadGateway)
		return
	}

	copyHeader(w.Header(), resp.Header)
	w.WriteHeader(resp.StatusCode)
	if resp.StatusCode != http.StatusSwitchingProtocols {
		_, _ = copyWithWebsocketBuffer(w, resp.Body)
		return
	}

	clientConn, _, err := http.NewResponseController(w).Hijack()
	if err != nil {
		return
	}
	defer clientConn.Close()

	_ = proxyWebsocketStreams(clientConn, backConn, clientConn)
}

func (p *Proxy) ProxyWebsocket(w protocol.ResponseWriter, req *http.Request) error {
	outReq := req.Clone(req.Context())
	outReq.Body = nil
	outReq.ContentLength = 0
	rewriteRequest(outReq, p.target)

	resp, err := p.transport.RoundTrip(outReq)
	if err != nil {
		_ = w.WriteRespHeaders(http.StatusBadGateway, http.Header{})
		return fmt.Errorf("round trip websocket origin: %w", err)
	}
	defer resp.Body.Close()

	if err := w.WriteRespHeaders(resp.StatusCode, cloneHeader(resp.Header)); err != nil {
		return fmt.Errorf("write websocket response headers: %w", err)
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		_, err := copyWithWebsocketBuffer(w, resp.Body)
		return err
	}

	backConn, ok := resp.Body.(io.ReadWriteCloser)
	if !ok {
		return fmt.Errorf("websocket origin response body is not writable")
	}

	return proxyWebsocketStreams(w, backConn, req.Body)
}

const defaultForwardedProto = "https"

func rewriteRequest(req *http.Request, target Target) {
	originalHost := req.Host
	req.URL.Scheme = target.URL.Scheme
	req.URL.Host = target.URL.Host

	switch {
	case target.PassHostHeader && originalHost != "":
		// Keep the inbound Host (nginx-style proxy_set_header Host $host).
		req.Host = originalHost
	case target.ServerName != "":
		req.Host = target.ServerName
	default:
		req.Host = target.URL.Host
	}

	if originalHost != "" {
		req.Header.Set("X-Forwarded-Host", originalHost)
	}
	// Traffic enters via Cloudflare HTTPS edge; tell origins the external scheme
	// so apps that build absolute/WS URLs prefer https/wss over http/ws.
	req.Header.Set("X-Forwarded-Proto", defaultForwardedProto)
}

func applyForwardedClientIPHeaders(outReq, inReq *http.Request) {
	clientIP, forwardedChain := forwardedClientIP(inReq.Header)
	if clientIP == "" {
		outReq.Header.Del("CF-Connecting-IP")
		outReq.Header.Del("X-Real-IP")
		outReq.Header.Del("X-Forwarded-For")
		return
	}
	outReq.Header.Set("CF-Connecting-IP", clientIP)
	outReq.Header.Set("X-Real-IP", clientIP)
	outReq.Header.Set("X-Forwarded-For", strings.Join(forwardedChain, ", "))
}

func forwardedClientIP(header http.Header) (string, []string) {
	if ip := normalizeIP(header.Get("CF-Connecting-IP")); ip != "" {
		return ip, normalizeForwardedChain(ip, parseForwardedChain(header.Get("X-Forwarded-For")))
	}
	chain := parseForwardedChain(header.Get("X-Forwarded-For"))
	if len(chain) > 0 {
		return chain[0], normalizeForwardedChain(chain[0], chain)
	}
	if ip := normalizeIP(header.Get("X-Real-IP")); ip != "" {
		return ip, []string{ip}
	}
	return "", nil
}

func parseForwardedChain(raw string) []string {
	parts := strings.Split(raw, ",")
	chain := make([]string, 0, len(parts))
	for _, part := range parts {
		if ip := normalizeIP(part); ip != "" {
			chain = append(chain, ip)
		}
	}
	return chain
}

func normalizeForwardedChain(clientIP string, chain []string) []string {
	if clientIP == "" {
		return nil
	}
	out := []string{clientIP}
	for _, ip := range chain {
		if ip == "" || ip == clientIP {
			continue
		}
		out = append(out, ip)
	}
	return out
}

func normalizeIP(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	addr, err := netip.ParseAddr(s)
	if err != nil {
		return ""
	}
	return addr.String()
}

func isWebsocketUpgrade(req *http.Request) bool {
	return strings.EqualFold(req.Header.Get("Upgrade"), "websocket")
}

func copyHeader(dst, src http.Header) {
	for key, values := range src {
		dst.Del(key)
		for _, value := range values {
			dst.Add(key, value)
		}
	}
}

func cloneHeader(src http.Header) http.Header {
	dst := make(http.Header, len(src))
	copyHeader(dst, src)
	return dst
}

func copyAndClose(errC chan<- error, dst io.WriteCloser, src io.Reader) {
	_, err := copyWithWebsocketBuffer(dst, src)
	_ = closeWriteOrClose(dst)
	errC <- err
}

func proxyWebsocketStreams(downstream io.Writer, upstream io.ReadWriteCloser, requestBody io.Reader) error {
	errC := make(chan error, 2)
	go copyAndClose(errC, upstream, requestBody)
	go func() {
		_, err := copyWithWebsocketBuffer(downstream, upstream)
		errC <- err
	}()

	var firstErr error
	for i := 0; i < 2; i++ {
		if err := <-errC; err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

type closeWriter interface {
	CloseWrite() error
}

func closeWriteOrClose(dst io.WriteCloser) error {
	if cw, ok := dst.(closeWriter); ok {
		return cw.CloseWrite()
	}
	return dst.Close()
}

func copyWithWebsocketBuffer(dst io.Writer, src io.Reader) (int64, error) {
	buf := getProxyCopyBuffer()
	n, err := io.CopyBuffer(dst, src, buf)
	putProxyCopyBuffer(buf)
	return n, err
}

func getProxyCopyBuffer() []byte {
	return copyBufferPool.Get().([]byte)
}

func putProxyCopyBuffer(buf []byte) {
	if cap(buf) != proxyCopyBufferSize {
		return
	}
	copyBufferPool.Put(buf[:proxyCopyBufferSize])
}

func newTransport(target Target) *http.Transport {
	tlsConfig := &tls.Config{
		InsecureSkipVerify: target.InsecureSkipVerify, // nolint: gosec
	}
	if target.ServerName != "" {
		tlsConfig.ServerName = target.ServerName
	}

	dialer := &net.Dialer{
		Timeout:   30 * time.Second,
		KeepAlive: 30 * time.Second,
	}

	return &http.Transport{
		Proxy:                 nil,
		DialContext:           dialer.DialContext,
		ForceAttemptHTTP2:     true,
		TLSClientConfig:       tlsConfig,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
		IdleConnTimeout:       90 * time.Second,
		MaxIdleConns:          256,
		MaxIdleConnsPerHost:   64,
		MaxConnsPerHost:       256,
	}
}

func TargetURLString(target Target) string {
	if target.URL == nil {
		return ""
	}
	u := *target.URL
	return u.String()
}
