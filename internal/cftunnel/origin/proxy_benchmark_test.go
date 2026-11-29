package origin

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

// Isolate proxy allocation and copy costs from network and TLS variability.
// Use -benchmem to compare allocations; this does not measure tunnel throughput.
func BenchmarkProxyHTTPResponseCopy(b *testing.B) {
	for _, size := range []int{1024, 256 * 1024} {
		b.Run(strconv.Itoa(size), func(b *testing.B) {
			target, err := ParseTarget("http://127.0.0.1:8080", "", false, false)
			if err != nil {
				b.Fatal(err)
			}
			proxy := NewProxy(target)
			proxy.proxy.Transport = benchmarkResponseTransport{body: strings.Repeat("x", size)}
			req := httptest.NewRequest(http.MethodGet, "https://public.example/", nil)
			writer := &benchmarkResponseWriter{header: make(http.Header)}
			b.ReportAllocs()
			b.SetBytes(int64(size))
			for b.Loop() {
				proxy.ServeHTTP(writer, req)
			}
			if writer.bytes != int64(b.N)*int64(size) {
				b.Fatalf("copied %d bytes, want %d", writer.bytes, int64(b.N)*int64(size))
			}
		})
	}
}

type benchmarkResponseTransport struct{ body string }

func (tr benchmarkResponseTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return &http.Response{
		StatusCode: http.StatusOK, Header: make(http.Header),
		Body: io.NopCloser(strings.NewReader(tr.body)), ContentLength: int64(len(tr.body)), Request: req,
	}, nil
}

type benchmarkResponseWriter struct {
	header http.Header
	bytes  int64
}

func (w *benchmarkResponseWriter) Header() http.Header { return w.header }
func (*benchmarkResponseWriter) WriteHeader(int)       {}
func (w *benchmarkResponseWriter) Write(p []byte) (int, error) {
	w.bytes += int64(len(p))
	return len(p), nil
}
