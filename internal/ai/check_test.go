//go:build kmdai

package ai

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// llamaServer imitates llama serve: /health without a key, the rest with
// key (when not ""), and a streamed answer cut off at its token limit.
func llamaServer(key, models, props string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			fmt.Fprint(w, `{"status":"ok"}`)
			return
		}
		if key != "" && r.Header.Get("Authorization") != "Bearer "+key {
			w.WriteHeader(401)
			fmt.Fprint(w, `{"error":{"code":401,"message":"Invalid API Key"}}`)
			return
		}
		switch r.URL.Path {
		case "/v1/models":
			fmt.Fprint(w, models)
		case "/props":
			fmt.Fprint(w, props)
		case "/v1/chat/completions":
			sse(w, `{"choices":[{"delta":{"reasoning_content":"ok"}}]}`, `{"choices":[{"delta":{},"finish_reason":"length"}]}`, `[DONE]`)
		default:
			http.NotFound(w, r)
		}
	})
}

const lfm = `{"data":[{"id":"LiquidAI/LFM3-VL-2B-GGUF:Q4_0"}]}`

// check runs Check against url with key, and returns its report.
func check(t *testing.T, url, key string) (report string, err error) {
	t.Helper()
	c := newClient(t, url)
	c.key = key
	var b bytes.Buffer
	err = c.Check(context.Background(), &b)
	return b.String(), err
}

func TestCheck(t *testing.T) {
	for _, tc := range []struct {
		name, props string
		want        []string
	}{
		{"vision", `{"modalities":{"vision":true}}`, []string{"health   ok\n", "model    LiquidAI/LFM3-VL-2B-GGUF:Q4_0\n", "images   yes\n", "latency  first token "}},
		{"no vision", `{"modalities":{"vision":false}}`, []string{"images   no: ", "(mmproj)", "latency  "}},
	} {
		srv := httptest.NewServer(llamaServer("", lfm, tc.props))
		report, err := check(t, srv.URL, "")
		srv.Close()
		if err != nil {
			t.Errorf("%s: Check: %v", tc.name, err)
		}
		for _, w := range append(tc.want, "server   "+srv.URL+" (TCP") {
			if !strings.Contains(report, w) {
				t.Errorf("%s: report lacks %q:\n%s", tc.name, w, report)
			}
		}
	}
}

func TestCheckUnixSocket(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "s")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Skip("no Unix sockets:", err)
	}
	srv := httptest.NewUnstartedServer(llamaServer("", lfm, `{}`))
	srv.Listener = ln
	srv.Start()
	defer srv.Close()
	report, err := check(t, "unix://"+sock, "")
	if err != nil || !strings.HasPrefix(report, "server   unix://"+sock+" (Unix socket)\nhealth   ok\n") {
		t.Errorf("Check = %v:\n%s", err, report)
	}
}

func TestDescribe(t *testing.T) {
	ep := endpoint{network: "tcp", address: "127.0.0.1:8091"}
	if d := ep.describe("linux"); !strings.Contains(d, "a Unix socket is safer") {
		t.Errorf("describe on Linux = %q, want the socket advice", d)
	}
	if d := ep.describe("windows"); d != "http://127.0.0.1:8091 (TCP)" {
		t.Errorf("describe on Windows = %q", d)
	}
}

func TestCheckDown(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close() // the server is down, or listens on another port
	_, err = check(t, "http://"+addr, "")
	for _, w := range []string{"no server at " + addr + " (", "is it running, and on this port?", seeSetup} {
		if err == nil || !strings.Contains(err.Error(), w) {
			t.Errorf("Check error %v lacks %q", err, w)
		}
	}
	_, err = check(t, "unix://"+filepath.Join(t.TempDir(), "none"), "")
	if err == nil || !strings.Contains(err.Error(), "is it running, and on this socket?") {
		t.Errorf("Check with no socket: %v", err)
	}
}

func TestCheckErrors(t *testing.T) {
	status := func(code int, msg string) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(code)
			fmt.Fprintf(w, `{"error":{"code":%d,"message":%q}}`, code, msg)
		})
	}
	for _, tc := range []struct {
		name    string
		h       http.Handler
		key     string // the key kmd sends
		wantErr string
	}{
		{"another server on the port", status(404, "Not Found"), "", "answers, but not as llama.cpp's llama serve (the local AI server answered 404: Not Found): check ai-url"},
		{"loading", status(503, "Loading model"), "", "is still loading the model (Loading model): try again in a moment"},
		{"key wanted on /health", status(401, "no"), "", "the server wants an API key (401): set ai-key-file"},
		{"no model", llamaServer("", `{"data":[]}`, `{}`), "", "the server has no model loaded"},
		{"key wanted", llamaServer("k", lfm, `{}`), "", "the server wants an API key (401): set ai-key-file"},
		{"wrong key", llamaServer("k", lfm, `{}`), "x", "the server refused the key (401)"},
	} {
		srv := httptest.NewServer(tc.h)
		_, err := check(t, srv.URL, tc.key)
		srv.Close()
		if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
			t.Errorf("%s: Check error %v, want %q", tc.name, err, tc.wantErr)
		}
	}
}

func TestCheckNotHTTP(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		conn, err := ln.Accept()
		if err == nil {
			fmt.Fprint(conn, "SSH-2.0-OpenSSH_9.9\r\n")
			conn.Close()
		}
	}()
	_, err = check(t, "http://"+ln.Addr().String(), "")
	if err == nil || !strings.Contains(err.Error(), "not as llama.cpp's llama serve (not an HTTP/1.x response") {
		t.Errorf("Check of an SSH server: %v", err)
	}
}

// A server that answers every request slowly, within the limits of each,
// cannot make --ai-check take longer than checkTime.
func TestCheckTime(t *testing.T) {
	defer func(d time.Duration) { checkTime = d }(checkTime)
	checkTime = 100 * time.Millisecond
	done := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			return
		}
		w.(http.Flusher).Flush()
		select { // the headers came: the body is due within limits.idle
		case <-done:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	defer close(done)
	start := time.Now()
	if _, err := check(t, srv.URL, ""); !errors.Is(err, errCheckTime) {
		t.Errorf("Check of a slow server: %v, want %v", err, errCheckTime)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("Check took %v", d)
	}
}
