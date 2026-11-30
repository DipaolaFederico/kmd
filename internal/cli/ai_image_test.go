//go:build kmdai

package cli

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"image/png"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/DipaolaFederico/kmd/internal/view"
)

// visionServer is a local AI server over loopback TCP that says whether
// its model takes images, and records the requests it gets.
type visionServer struct {
	url  string
	mu   sync.Mutex
	got  []string // "METHOD /path"
	chat string   // the body of the last chat request
}

func newVisionServer(t *testing.T, vision bool) *visionServer {
	t.Helper()
	v := &visionServer{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		v.mu.Lock()
		v.got = append(v.got, r.Method+" "+r.URL.Path)
		v.mu.Unlock()
		switch r.URL.Path {
		case "/v1/models":
			_, _ = io.WriteString(w, `{"data":[{"id":"vl"}]}`)
		case "/props":
			_, _ = io.WriteString(w, `{"modalities":{"vision":`+map[bool]string{true: "true", false: "false"}[vision]+`}}`)
		case "/v1/chat/completions":
			v.mu.Lock()
			v.chat = string(body)
			v.mu.Unlock()
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"A *gradient*.\"}}]}\n\ndata: [DONE]\n\n")
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	v.url = srv.URL
	return v
}

func (v *visionServer) requests() []string {
	v.mu.Lock()
	defer v.mu.Unlock()
	return append([]string(nil), v.got...)
}

// imageQuery opens doc in the viewer with the AI at url and returns the
// assistant and the query for the first image of its page.
func imageQuery(t *testing.T, url, doc string) (view.Assistant, view.Query) {
	t.Helper()
	opt := viewerOptions(t, "ai = on\nai-url = "+url+"\n", doc)
	if len(opt.First.ImageRefs) == 0 {
		t.Fatal("the page has no image")
	}
	return opt.Assistant, view.Query{Path: doc, Image: &opt.First.ImageRefs[0]}
}

func TestAIDescribeImage(t *testing.T) {
	srv := newVisionServer(t, true)
	pic := gradientPNG(t)
	doc := writeFile(t, "doc/doc.md", "# Doc\n\n![Gradient](pic.png)\n")
	if err := os.WriteFile(filepath.Join(filepath.Dir(doc), "pic.png"), pic, 0o600); err != nil {
		t.Fatal(err)
	}
	a, q := imageQuery(t, srv.url, doc)
	got, err := collect(t, context.Background(), a, q)
	if err != nil || len(got) == 0 || got[len(got)-1].Lines == nil {
		t.Fatalf("answers %+v, err %v", got, err)
	}
	if text := strings.Join(got[len(got)-1].Lines(40), "\n"); !strings.Contains(text, "gradient") || strings.Contains(text, "*") {
		t.Errorf("answer:\n%s", text)
	}
	if !strings.Contains(srv.chat, `"url":"data:image/png;base64,`+base64.StdEncoding.EncodeToString(pic)+`"`) {
		t.Errorf("the request does not carry the image: %.300s", srv.chat)
	}
}

// Without image support, or with an image too large, no description is
// asked for; a large image is refused before any request.
func TestAIDescribeImageRefused(t *testing.T) {
	dir := t.TempDir()
	doc := filepath.Join(dir, "doc.md")
	for name, data := range map[string][]byte{"pic.png": gradientPNG(t), "big.png": noisePNG(t, 1000)} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		vision bool
		image  string
		want   string
		none   bool // not even the server's model is asked about
	}{
		{false, "pic.png", "does not accept images", false},
		{true, "big.png", "the local AI is sent images of at most 2048 KiB", true},
	} {
		srv := newVisionServer(t, tc.vision)
		if err := os.WriteFile(doc, []byte("![x]("+tc.image+")\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		a, q := imageQuery(t, srv.url, doc)
		_, err := collect(t, context.Background(), a, q)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err %v, want %q", tc.image, err, tc.want)
		}
		got := srv.requests()
		if slices.Contains(got, "POST /v1/chat/completions") || tc.none && len(got) > 0 {
			t.Errorf("%s: requests %q", tc.image, got)
		}
	}
}

// noisePNG is an n×n PNG of random pixels, which do not compress: about
// 4n² bytes.
func noisePNG(t *testing.T, n int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, n, n))
	r := rand.New(rand.NewPCG(1, 2))
	for i := range img.Pix {
		img.Pix[i] = byte(r.Uint32())
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// For standard input read with --base, whose images are on the web, only
// data: URIs are read, as when kmd draws them.
func TestAIDescribeImageOfStdin(t *testing.T) {
	pic := gradientPNG(t) // read before leaving the package's folder
	t.Chdir(t.TempDir())
	if err := os.WriteFile("pic.png", pic, 0o600); err != nil {
		t.Fatal(err)
	}
	srv := newVisionServer(t, true)
	cfg := writeConfig(t, "ai = on\nai-url = "+srv.url+"\n")
	var opt view.Options
	run(t, func(e *Env) {
		e.StdoutTTY, e.Cols, e.Rows = true, 80, 24
		e.Stdin = strings.NewReader("![x](pic.png)\n")
		e.Getenv = envMap(map[string]string{"KMD_CONFIG": cfg, "HOME": t.TempDir()})
		e.View = func(o view.Options) error { opt = o; return nil }
	}, "--view", "--base", "https://example.com/doc.md")
	if opt.First == nil || len(opt.First.ImageRefs) != 1 {
		t.Fatalf("viewer page %+v", opt.First)
	}
	_, err := collect(t, context.Background(), opt.Assistant, view.Query{Image: &opt.First.ImageRefs[0]})
	if err == nil || !strings.Contains(err.Error(), "cannot read the image") || len(srv.requests()) > 0 {
		t.Errorf("err %v, requests %q", err, srv.requests())
	}
}
