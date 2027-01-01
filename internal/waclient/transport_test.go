package waclient

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The cap is on the bytes read, whatever the sender declared.
func TestBoundedTransport(t *testing.T) {
	body := strings.Repeat("x", 3<<20)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/chunked" {
			w.(http.Flusher).Flush() // no Content-Length: the size is not announced
		}
		_, _ = io.WriteString(w, body)
	}))
	defer srv.Close()
	c := BoundedHTTPClient()
	get := func(path string, limit int64) ([]byte, error) {
		req, _ := http.NewRequestWithContext(WithBodyLimit(context.Background(), limit), http.MethodGet, srv.URL+path, nil)
		resp, err := c.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		return io.ReadAll(resp.Body)
	}
	if _, err := get("/announced", 1<<20); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("announced size: %v", err)
	}
	b, err := get("/chunked", 1<<20)
	if !errors.Is(err, ErrTooLarge) || len(b) > 1<<20 {
		t.Fatalf("unannounced size: read %d, %v", len(b), err)
	}
	if b, err := get("/chunked", 4<<20); err != nil || len(b) != len(body) {
		t.Fatalf("within limit: %d %v", len(b), err)
	}
}
