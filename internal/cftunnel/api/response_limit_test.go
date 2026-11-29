package api

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestQuickTunnelResponseSizeBoundary(t *testing.T) {
	t.Parallel()
	const valid = `{"success":true,"result":{"id":"11111111-1111-1111-1111-111111111111","hostname":"demo.trycloudflare.com","account_tag":"acct","secret":"c2VjcmV0"}}`
	for _, extra := range []int{0, 1} {
		body := valid + strings.Repeat(" ", maxQuickTunnelResponseSize-len(valid)+extra)
		client := NewClient("http://quick.test", "test")
		client.httpClient.Transport = quickResponseTransport(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
		})
		reservation, err := client.CreateQuickTunnel(context.Background())
		if extra == 0 {
			if err != nil || reservation == nil {
				t.Fatalf("response at size limit rejected: %v", err)
			}
		} else if err == nil || !strings.Contains(err.Error(), "response exceeds") || reservation != nil {
			t.Fatalf("oversized response accepted/truncated: reservation=%v, error=%v", reservation, err)
		}
	}
}

func TestQuickTunnelOversizedResponseStopsReadingAndClosesBody(t *testing.T) {
	t.Parallel()
	for _, status := range []int{http.StatusOK, http.StatusTooManyRequests, http.StatusInternalServerError} {
		body := &unboundedQuickResponse{}
		attempts := 0
		client := NewClient("http://quick.test", "test")
		client.httpClient.Transport = quickResponseTransport(func(*http.Request) (*http.Response, error) {
			attempts++
			return &http.Response{StatusCode: status, Body: body, ContentLength: -1}, nil
		})
		_, err := client.CreateQuickTunnel(context.Background())
		if err == nil || !strings.Contains(err.Error(), "response exceeds") {
			t.Fatalf("status %d: expected size error, got %v", status, err)
		}
		if body.read != maxQuickTunnelResponseSize+1 || !body.closed || attempts != 1 {
			t.Fatalf("status %d: read=%d, closed=%v, attempts=%d", status, body.read, body.closed, attempts)
		}
	}
}

type quickResponseTransport func(*http.Request) (*http.Response, error)

func (f quickResponseTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type unboundedQuickResponse struct {
	read   int
	closed bool
}

func (r *unboundedQuickResponse) Read(p []byte) (int, error) {
	clear(p)
	r.read += len(p)
	return len(p), nil
}
func (r *unboundedQuickResponse) Close() error { r.closed = true; return nil }
