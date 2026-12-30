package main

import (
	"bytes"
	"compress/gzip"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func gzipBytes(t *testing.T, b []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(b); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func gunzipBytes(t *testing.T, b []byte) []byte {
	t.Helper()
	zr, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	out, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestProxyRewritesHTMLAndStripsBasePath(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			t.Errorf("upstream path = %q, want /", r.URL.Path)
		}
		if got := r.Header.Get("Accept-Encoding"); got != "gzip" {
			t.Errorf("Accept-Encoding = %q, want gzip", got)
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		io.WriteString(w, `<html><head></head><body><script src="/assets/app.js"></script></body></html>`)
	}))
	defer upstream.Close()

	cfg := defaultProxyConfig()
	cfg.target = strings.TrimPrefix(upstream.URL, "http://")
	cfg.basePath = "/myapp"
	proxy := httptest.NewServer(newDirectProxyHandler(cfg))
	defer proxy.Close()

	resp, err := http.Get(proxy.URL + "/myapp/")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	html := string(body)
	if !strings.Contains(html, `<base href="/myapp/">`) {
		t.Fatalf("missing base href: %s", html)
	}
	if !strings.Contains(html, `src="./assets/app.js"`) {
		t.Fatalf("missing rewritten asset path: %s", html)
	}
	if !strings.Contains(html, `var b='/myapp'`) {
		t.Fatalf("interceptor missing configured base path: %s", html)
	}
}

func TestProxyGzipRoundTrip(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/css")
		w.Header().Set("Content-Encoding", "gzip")
		w.Write(gzipBytes(t, []byte(`body{background:url(/img/bg.png)}`)))
	}))
	defer upstream.Close()

	cfg := defaultProxyConfig()
	cfg.target = strings.TrimPrefix(upstream.URL, "http://")
	proxy := httptest.NewServer(newDirectProxyHandler(cfg))
	defer proxy.Close()

	req, _ := http.NewRequest(http.MethodGet, proxy.URL+"/app.css", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.Header.Get("Content-Encoding") != "gzip" {
		t.Fatalf("expected gzip response, encoding=%q body=%q", resp.Header.Get("Content-Encoding"), raw)
	}
	plain := string(gunzipBytes(t, raw))
	if !strings.Contains(plain, `url(./img/bg.png)`) {
		t.Fatalf("css not rewritten: %s", plain)
	}
}

func TestProxySizeCapPassesThroughFullBody(t *testing.T) {
	payload := bytes.Repeat([]byte("a"), 64)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/javascript")
		w.Write(payload)
	}))
	defer upstream.Close()

	cfg := defaultProxyConfig()
	cfg.target = strings.TrimPrefix(upstream.URL, "http://")
	cfg.maxRewriteBodyBytes = 16
	proxy := httptest.NewServer(newDirectProxyHandler(cfg))
	defer proxy.Close()

	resp, err := http.Get(proxy.URL + "/big.js")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	got, _ := io.ReadAll(resp.Body)
	if !bytes.Equal(got, payload) {
		t.Fatalf("size-cap passthrough truncated body: got %d bytes, want %d", len(got), len(payload))
	}
}

func TestProxySizeCapChunkedPassesThroughFullBody(t *testing.T) {
	payload := bytes.Repeat([]byte("b"), 64)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/javascript")
		flusher, _ := w.(http.Flusher)
		w.WriteHeader(http.StatusOK)
		if flusher != nil {
			flusher.Flush()
		}
		w.Write(payload)
	}))
	defer upstream.Close()

	cfg := defaultProxyConfig()
	cfg.target = strings.TrimPrefix(upstream.URL, "http://")
	cfg.maxRewriteBodyBytes = 16
	proxy := httptest.NewServer(newDirectProxyHandler(cfg))
	defer proxy.Close()

	resp, err := http.Get(proxy.URL + "/chunked.js")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	got, _ := io.ReadAll(resp.Body)
	if !bytes.Equal(got, payload) {
		t.Fatalf("chunked size-cap passthrough truncated body: got %d bytes, want %d (%q)", len(got), len(payload), got)
	}
}

func TestProxyGzipSizeCapPassesThroughFullBody(t *testing.T) {
	plain := bytes.Repeat([]byte("c"), 64)
	compressed := gzipBytes(t, plain)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/javascript")
		w.Header().Set("Content-Encoding", "gzip")
		w.Write(compressed)
	}))
	defer upstream.Close()

	cfg := defaultProxyConfig()
	cfg.target = strings.TrimPrefix(upstream.URL, "http://")
	// Cap sits between compressed and decompressed sizes so the after-read
	// gzip path is exercised rather than the Content-Length shortcut.
	cfg.maxRewriteBodyBytes = int64(len(compressed) + 8)
	if cfg.maxRewriteBodyBytes >= int64(len(plain)) {
		t.Fatalf("compressed payload %d is not smaller than plain %d", len(compressed), len(plain))
	}
	proxy := httptest.NewServer(newDirectProxyHandler(cfg))
	defer proxy.Close()

	req, _ := http.NewRequest(http.MethodGet, proxy.URL+"/big.js", nil)
	req.Header.Set("Accept-Encoding", "identity")
	resp, err := http.DefaultTransport.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	got, _ := io.ReadAll(resp.Body)
	if resp.Header.Get("Content-Encoding") != "gzip" {
		t.Fatalf("expected original gzip encoding, got %q", resp.Header.Get("Content-Encoding"))
	}
	if !bytes.Equal(got, compressed) {
		t.Fatalf("gzip size-cap passthrough truncated body: got %d bytes, want %d", len(got), len(compressed))
	}
}

func TestProxyPassthroughTrailingSlashPrefix(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		io.WriteString(w, `<html><head></head><body>api</body></html>`)
	}))
	defer upstream.Close()

	cfg := defaultProxyConfig()
	cfg.target = strings.TrimPrefix(upstream.URL, "http://")
	cfg.passthroughPaths = parsePassthroughPaths("/api/")
	proxy := httptest.NewServer(newDirectProxyHandler(cfg))
	defer proxy.Close()

	resp, err := http.Get(proxy.URL + "/api/v1")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if strings.Contains(string(body), "__adaptr_base") {
		t.Fatalf("PASSTHROUGH_PATHS=/api/ should skip rewriting /api/v1: %s", body)
	}
}

func TestProxySizeCapStreamsRemainder(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/javascript")
		flusher, _ := w.(http.Flusher)
		w.WriteHeader(http.StatusOK)
		w.Write(bytes.Repeat([]byte("x"), 32))
		if flusher != nil {
			flusher.Flush()
		}
		close(started)
		<-release
		w.Write([]byte("tail"))
	}))
	defer upstream.Close()

	cfg := defaultProxyConfig()
	cfg.target = strings.TrimPrefix(upstream.URL, "http://")
	cfg.maxRewriteBodyBytes = 16
	proxy := httptest.NewServer(newDirectProxyHandler(cfg))
	defer proxy.Close()

	type result struct {
		resp *http.Response
		err  error
	}
	got := make(chan result, 1)
	go func() {
		resp, err := http.Get(proxy.URL + "/stream.js")
		got <- result{resp: resp, err: err}
	}()

	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("upstream never started")
	}

	// ModifyResponse must return before the client sees headers. If the
	// remainder is fully buffered, Get stays blocked until release is closed.
	var resp *http.Response
	select {
	case r := <-got:
		if r.err != nil {
			t.Fatal(r.err)
		}
		resp = r.resp
	case <-time.After(500 * time.Millisecond):
		close(release)
		t.Fatal("response headers blocked; size-cap remainder was fully buffered")
	}
	defer resp.Body.Close()

	close(release)
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	want := append(bytes.Repeat([]byte("x"), 32), []byte("tail")...)
	if !bytes.Equal(body, want) {
		t.Fatalf("streamed size-cap body = %q, want %q", body, want)
	}
}

func TestProxyPassthroughDoesNotRewrite(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		io.WriteString(w, `<html><head></head><body>api</body></html>`)
	}))
	defer upstream.Close()

	cfg := defaultProxyConfig()
	cfg.target = strings.TrimPrefix(upstream.URL, "http://")
	cfg.passthroughPaths = []string{"/api"}
	proxy := httptest.NewServer(newDirectProxyHandler(cfg))
	defer proxy.Close()

	resp, err := http.Get(proxy.URL + "/api/v1")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if strings.Contains(string(body), "__adaptr_base") {
		t.Fatalf("passthrough HTML should not be rewritten: %s", body)
	}

	resp, err = http.Get(proxy.URL + "/apiary")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ = io.ReadAll(resp.Body)
	if !strings.Contains(string(body), "__adaptr_base") {
		t.Fatalf("/apiary should not match passthrough prefix /api: %s", body)
	}
}

func TestProxyUnsupportedEncodingPassesThrough(t *testing.T) {
	payload := []byte("not-really-deflate")
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.Header().Set("Content-Encoding", "deflate")
		w.Write(payload)
	}))
	defer upstream.Close()

	cfg := defaultProxyConfig()
	cfg.target = strings.TrimPrefix(upstream.URL, "http://")
	proxy := httptest.NewServer(newDirectProxyHandler(cfg))
	defer proxy.Close()

	req, _ := http.NewRequest(http.MethodGet, proxy.URL+"/", nil)
	req.Header.Set("Accept-Encoding", "identity")
	resp, err := http.DefaultTransport.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	got, _ := io.ReadAll(resp.Body)
	if resp.Header.Get("Content-Encoding") != "deflate" {
		t.Fatalf("encoding = %q", resp.Header.Get("Content-Encoding"))
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("deflate body was modified: %q", got)
	}
}

func TestHealthEndpoints(t *testing.T) {
	cfg := defaultProxyConfig()
	cfg.target = "127.0.0.1:1"
	proxy := httptest.NewServer(newDirectProxyHandler(cfg))
	defer proxy.Close()

	for _, path := range []string{"/health", "/_adaptr/health"} {
		resp, err := http.Get(proxy.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 200 || !strings.Contains(string(body), `"status":"ok"`) {
			t.Fatalf("%s: status=%d body=%s", path, resp.StatusCode, body)
		}
	}
}

func TestErrorPageEscapesPath(t *testing.T) {
	cfg := defaultProxyConfig()
	cfg.target = "127.0.0.1:1"
	proxy := httptest.NewServer(newDirectProxyHandler(cfg))
	defer proxy.Close()

	resp, err := http.Get(proxy.URL + `/missing/<script>alert(1)</script>`)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if strings.Contains(string(body), "<script>alert(1)</script>") {
		t.Fatalf("error page reflected unescaped path: %s", body)
	}
	if strings.Contains(string(body), "<script>") {
		t.Fatalf("error page reflected a raw script tag: %s", body)
	}
}

func TestWebSocketStripsBasePath(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	gotPath := make(chan string, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		buf := make([]byte, 2048)
		n, _ := conn.Read(buf)
		req := string(buf[:n])
		line := strings.Split(req, "\r\n")[0]
		gotPath <- line
		conn.Write([]byte("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n\r\n"))
	}()

	cfg := defaultProxyConfig()
	cfg.target = ln.Addr().String()
	cfg.basePath = "/myapp"
	proxy := httptest.NewServer(newDirectProxyHandler(cfg))
	defer proxy.Close()

	conn, err := net.Dial("tcp", strings.TrimPrefix(proxy.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_, err = conn.Write([]byte("GET /myapp/socket HTTP/1.1\r\nHost: localhost\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n\r\n"))
	if err != nil {
		t.Fatal(err)
	}

	select {
	case line := <-gotPath:
		if !strings.Contains(line, "GET /socket ") {
			t.Fatalf("upstream websocket request line = %q, want stripped /socket", line)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for upstream websocket request")
	}
}

func TestXForwardedForNotDuplicated(t *testing.T) {
	var seen string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = r.Header.Get("X-Forwarded-For")
		w.Header().Set("Content-Type", "text/plain")
		io.WriteString(w, "ok")
	}))
	defer upstream.Close()

	cfg := defaultProxyConfig()
	cfg.target = strings.TrimPrefix(upstream.URL, "http://")
	proxy := httptest.NewServer(newDirectProxyHandler(cfg))
	defer proxy.Close()

	resp, err := http.Get(proxy.URL + "/plain")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if seen == "" {
		t.Fatal("expected X-Forwarded-For to be set")
	}
	parts := strings.Split(seen, ",")
	if len(parts) != 1 {
		t.Fatalf("X-Forwarded-For duplicated: %q", seen)
	}
}
