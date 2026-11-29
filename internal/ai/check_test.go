//go:build kmdai

package ai

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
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

func check(t *testing.T, cfg Config) (report string, err error) {
	t.Helper()
	var b bytes.Buffer
	err = Check(context.Background(), cfg, &b)
	return b.String(), err
}

func TestCheck(t *testing.T) {
	for _, tc := range []struct {
		name, props string
		want        []string
	}{
		{"vision", `{"modalities":{"vision":true}}`, []string{"health   ok\n", "model    LiquidAI/LFM3-VL-2B-GGUF:Q4_0\n", "images   yes\n", "latency  first token "}},
		{"no vision", `{"modalities":{"vision":false}}`, []string{"images   no: describing images needs a vision model with its projector (mmproj) — see kmd --ai-setup\n", "latency  "}},
	} {
		srv := httptest.NewServer(llamaServer("", lfm, tc.props))
		report, err := check(t, Config{URL: srv.URL})
		srv.Close()
		if err != nil {
			t.Errorf("%s: Check: %v", tc.name, err)
		}
		for _, w := range append(tc.want, "server   "+srv.URL+" (TCP: ") {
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
	report, err := check(t, Config{URL: "unix://" + sock})
	if err != nil || !strings.HasPrefix(report, "server   unix://"+sock+" (Unix socket)\nhealth   ok\n") {
		t.Errorf("Check = %v:\n%s", err, report)
	}
}

func TestCheckDown(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close() // the server is down, or listens on another port
	_, err = check(t, Config{URL: "http://" + addr})
	want := "no server at " + addr + " (connect: connection refused): is it running, and on this port? — see kmd --ai-setup"
	if err == nil || err.Error() != want {
		t.Errorf("Check error\n got %v\nwant %s", err, want)
	}
	_, err = check(t, Config{URL: "unix://" + filepath.Join(t.TempDir(), "none")})
	if err == nil || !strings.Contains(err.Error(), "is it running, and on this socket?") {
		t.Errorf("Check with no socket: %v", err)
	}
}

func TestCheckErrors(t *testing.T) {
	notLlama := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })
	loading := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(503)
		fmt.Fprint(w, `{"error":{"code":503,"message":"Loading model"}}`)
	})
	for _, tc := range []struct {
		name    string
		h       http.Handler
		key     string // the key kmd sends
		wantErr string
	}{
		{"another server on the port", notLlama, "", "answers, but not as llama.cpp's llama serve (the local AI server answered 404: Not Found): check ai-url"},
		{"loading", loading, "", "is still loading the model (Loading model): try again in a moment"},
		{"no model", llamaServer("", `{"data":[]}`, `{}`), "", "the server has no model loaded: start it with the model — see kmd --ai-setup"},
		{"key wanted", llamaServer("k", lfm, `{}`), "", "the server wants an API key (401): set ai-key-file"},
		{"wrong key", llamaServer("k", lfm, `{}`), "x", "the server refused the key (401)"},
	} {
		srv := httptest.NewServer(tc.h)
		c := newClient(t, srv.URL)
		c.key = tc.key
		var b bytes.Buffer
		err := c.check(context.Background(), &b)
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
	_, err = check(t, Config{URL: "http://" + ln.Addr().String()})
	if err == nil || !strings.Contains(err.Error(), "not as llama.cpp's llama serve (not an HTTP/1.x response") {
		t.Errorf("Check of an SSH server: %v", err)
	}
}

func TestCheckConfig(t *testing.T) {
	if _, err := check(t, Config{URL: "http://example.com"}); err == nil || !strings.Contains(err.Error(), "ai-url") {
		t.Errorf("Check with a remote ai-url: %v", err)
	}
}
