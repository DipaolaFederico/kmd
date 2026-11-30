//go:build kmdai

package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DipaolaFederico/kmd/internal/testlimit"
	"github.com/DipaolaFederico/kmd/internal/view"
)

// fakeServer is a local AI server on a Unix socket: each request gets the
// response of serve, and closed receives once its connection is closed.
type fakeServer struct {
	url    string
	prompt chan string // the user message of each request
	closed chan struct{}
}

func newFakeServer(t *testing.T, serve func(w *bufio.Writer)) *fakeServer {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "s.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	f := &fakeServer{url: "unix://" + sock, prompt: make(chan string, 4), closed: make(chan struct{}, 4)}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go f.handle(conn, serve)
		}
	}()
	return f
}

func (f *fakeServer) handle(conn net.Conn, serve func(w *bufio.Writer)) {
	defer func() { f.closed <- struct{}{} }()
	defer func() { _ = conn.Close() }()
	req, err := http.ReadRequest(bufio.NewReader(conn))
	if err != nil {
		return
	}
	var body struct {
		Messages []struct{ Content string } `json:"messages"`
	}
	if json.NewDecoder(req.Body).Decode(&body) == nil && len(body.Messages) == 2 {
		f.prompt <- body.Messages[1].Content
	}
	w := bufio.NewWriter(conn)
	_, _ = w.WriteString("HTTP/1.1 200 OK\r\nContent-Type: text/event-stream\r\n\r\n")
	serve(w)
	_ = w.Flush()
	_, _ = io.Copy(io.Discard, conn) // until kmd closes the connection
}

// nextPrompt returns the user message of the next request.
func (f *fakeServer) nextPrompt(t *testing.T) string {
	t.Helper()
	select {
	case p := <-f.prompt:
		return p
	case <-time.After(testlimit.Scale() * 5 * time.Second):
		t.Fatal("no request reached the server")
		return ""
	}
}

func event(w *bufio.Writer, delta string) {
	_, _ = w.WriteString(`data: {"choices":[{"delta":` + delta + "}]}\n\n")
	_ = w.Flush()
}

// viewerOptions runs kmd on args with the config body and returns the
// options it gave the viewer.
func viewerOptions(t *testing.T, body string, args ...string) view.Options {
	t.Helper()
	var got view.Options
	cfg := writeConfig(t, body)
	r := run(t, func(e *Env) {
		e.StdoutTTY, e.Cols, e.Rows = true, 80, 24
		e.Getenv = envMap(map[string]string{"KMD_CONFIG": cfg, "HOME": t.TempDir()})
		e.View = func(o view.Options) error { got = o; return nil }
	}, append([]string{"--view"}, args...)...)
	if r.code != 0 || got.Assistant == nil {
		t.Fatalf("viewer not used, or without an assistant: %+v", r)
	}
	return got
}

// collect runs q (a summary, or a question) to the end and returns the answers it gave.
func collect(t *testing.T, ctx context.Context, a view.Assistant, q view.Query) ([]view.Answer, error) {
	t.Helper()
	run, err := a.Ask(q)
	if err != nil {
		t.Fatal(err)
	}
	var got []view.Answer
	err = run(ctx, func(a view.Answer) { got = append(got, a) })
	return got, err
}

func TestAIViewerSummary(t *testing.T) {
	srv := newFakeServer(t, func(w *bufio.Writer) {
		event(w, `{"reasoning_content":"hmm"}`)
		event(w, `{"content":"It is **about** cats"}`)
		event(w, `{"content":" \u001b[31mand dogs."}`)
		_, _ = w.WriteString("data: [DONE]\n\n")
	})
	doc := writeFile(t, "doc.md", "# Pets\n\nCats and dogs.\n")
	opt := viewerOptions(t, "ai = on\nai-url = "+srv.url+"\n", doc)
	got, err := collect(t, context.Background(), opt.Assistant, view.Query{Path: doc, Document: opt.First.Source})
	if err != nil || len(got) < 3 {
		t.Fatalf("answers %+v, err %v", got, err)
	}
	if prompt := srv.nextPrompt(t); !strings.Contains(prompt, "<document>\n# Pets\n\nCats and dogs.\n\n</document>") {
		t.Errorf("prompt:\n%s", prompt)
	}
	if got[0].About != "the document" || got[0].Lines != nil || !got[1].Thinking {
		t.Errorf("the first answers: %+v", got[:2])
	}
	last := got[len(got)-1]
	text := strings.Join(last.Lines(40), "\n")
	if last.Thinking || !strings.Contains(text, "about") || strings.Contains(text, "**") ||
		!strings.Contains(text, "and dogs.") || strings.Contains(text, "\x1b[31m") {
		t.Errorf("the rendered answer:\n%q", text)
	}
}

// A question goes after the same document as the summary, so that the
// server's prompt cache can reuse what it read for one in the other.
func TestAIViewerQuestion(t *testing.T) {
	srv := newFakeServer(t, func(w *bufio.Writer) {
		event(w, `{"content":"Two."}`)
		_, _ = w.WriteString("data: [DONE]\n\n")
	})
	doc := writeFile(t, "doc.md", "# Pets\n\nCats and dogs.\n")
	opt := viewerOptions(t, "ai = on\nai-url = "+srv.url+"\n", doc)
	q := view.Query{Path: doc, Document: opt.First.Source}
	if _, err := collect(t, context.Background(), opt.Assistant, q); err != nil {
		t.Fatal(err)
	}
	summary := srv.nextPrompt(t)
	q.Question = "How many pets?"
	got, err := collect(t, context.Background(), opt.Assistant, q)
	if err != nil || got[0].About != "the document" {
		t.Fatalf("answers %+v, err %v", got, err)
	}
	question := srv.nextPrompt(t)
	prefix := summary[:strings.Index(summary, "</document>")]
	if !strings.HasPrefix(question, prefix) || !strings.Contains(question, "How many pets?") {
		t.Errorf("summary prompt:\n%s\nquestion prompt:\n%s", summary, question)
	}
}

func TestAIViewerSummaryOfASection(t *testing.T) {
	srv := newFakeServer(t, func(w *bufio.Writer) { _, _ = w.WriteString("data: [DONE]\n\n") })
	doc := writeFile(t, "doc.md", "# Big\n")
	opt := viewerOptions(t, "ai = on\nai-url = "+srv.url+"\n", doc)
	long := strings.Repeat("filler line\n", 4000) // over 32 KiB
	got, err := collect(t, context.Background(), opt.Assistant, view.Query{Document: "# Big\n\n" + long + "## Part\n\nshort\n", Section: &view.SectionRef{Heading: "Part"}})
	if err != nil || got[0].About != "“Part”" {
		t.Errorf("about %q, err %v", got[0].About, err)
	}
	if prompt := srv.nextPrompt(t); !strings.Contains(prompt, "<document>\n## Part\n\nshort\n\n</document>") {
		t.Errorf("prompt:\n%s", prompt)
	}
	got, _ = collect(t, context.Background(), opt.Assistant, view.Query{Document: long + long}) // above the first heading
	if got[0].About != "the document (its first 32 KiB)" {
		t.Errorf("about %q", got[0].About)
	}
	_ = srv.nextPrompt(t)
	// a section chosen in the outline is sent though the document fits
	got, _ = collect(t, context.Background(), opt.Assistant, view.Query{Document: "# Big\n\nintro\n\n## Part\n\nshort\n", Section: &view.SectionRef{Heading: "Part"}, OnlySection: true})
	if got[0].About != "“Part”" {
		t.Errorf("about %q", got[0].About)
	}
	if prompt := srv.nextPrompt(t); !strings.Contains(prompt, "<document>\n## Part\n\nshort\n\n</document>") || strings.Contains(prompt, "intro") {
		t.Errorf("prompt:\n%s", prompt)
	}
	// on a page of two documents, the second with front matter, which
	// the joined source parses as a heading "title: x": found by its text
	page := joinSources([]docSource{{"a.md", "# A\n\naaa\n"}, {"b.md", "---\ntitle: x\n---\n# B\n\nbbb\n\n# B\n\nagain\n"}}, false)
	got, _ = collect(t, context.Background(), opt.Assistant, view.Query{Document: page, Section: &view.SectionRef{Heading: "B", Nth: 1}, OnlySection: true})
	if got[0].About != "“B”" {
		t.Errorf("about %q", got[0].About)
	}
	if prompt := srv.nextPrompt(t); !strings.Contains(prompt, "<document>\n# B\n\nagain\n") || strings.Contains(prompt, "bbb") {
		t.Errorf("prompt:\n%s", prompt)
	}
	// a document's title heading, named with its folder as in the outline
	page = joinSources([]docSource{{"docs/a.md", "aaa\n"}, {"docs/b.md", "bbb\n"}}, true)
	_, _ = collect(t, context.Background(), opt.Assistant, view.Query{Document: page, Section: &view.SectionRef{Heading: "docs/a.md"}, OnlySection: true})
	if prompt := srv.nextPrompt(t); !strings.Contains(prompt, "aaa") || strings.Contains(prompt, "bbb") {
		t.Errorf("prompt:\n%s", prompt)
	}
	// one that is gone is not replaced by the document
	if _, err := collect(t, context.Background(), opt.Assistant, view.Query{Document: "# Big\n", Section: &view.SectionRef{Heading: "Gone"}, OnlySection: true}); !errors.Is(err, errNoSection) {
		t.Errorf("err %v", err)
	}
}

// Cancelling a summary while the server is still working closes the
// connection: nothing is left running or connected.
func TestAIViewerSummaryCancel(t *testing.T) {
	srv := newFakeServer(t, func(w *bufio.Writer) { event(w, `{"content":"Partial"}`) })
	doc := writeFile(t, "doc.md", "# Doc\n")
	opt := viewerOptions(t, "ai = on\nai-url = "+srv.url+"\n", doc)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	run, err := opt.Assistant.Ask(view.Query{Document: "# Doc\n"})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error)
	go func() {
		done <- run(ctx, func(a view.Answer) {
			if a.Lines != nil {
				cancel() // the answer has started: the user presses Esc
			}
		})
	}()
	limit := time.After(testlimit.Scale() * 5 * time.Second)
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("stream ended with %v", err)
		}
	case <-limit:
		t.Fatal("the stream does not stop when cancelled")
	}
	select {
	case <-srv.closed:
	case <-limit:
		t.Fatal("the connection is still open")
	}
}

func TestAIViewerOff(t *testing.T) {
	doc := writeFile(t, "doc.md", "# Doc\n")
	for body, want := range map[string]string{
		"":                                       "the AI is off: set ai = on",
		"ai = on\nai-url = http://example.com\n": `ai-url "http://example.com"`,
	} {
		opt := viewerOptions(t, body, doc)
		_, err := opt.Assistant.Ask(view.Query{Document: "# Doc\n"})
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: Ask error %v, want %q", body, err, want)
		}
	}
}
