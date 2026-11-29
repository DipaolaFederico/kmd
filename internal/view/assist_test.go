package view

import (
	"context"
	"errors"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/DipaolaFederico/kmd/internal/testlimit"
)

// fakeAssistant streams the answers the test sends on parts, then ends
// with the error sent on end; it records the queries it got.
type fakeAssistant struct {
	queries []Query
	err     error // returned by Summary
	parts   chan Answer
	end     chan error
	ctxDone chan struct{} // receives once per stream that saw its context cancelled
	section [2]string     // what Query.Section returned, read by the stream
}

func newFakeAssistant() *fakeAssistant {
	return &fakeAssistant{parts: make(chan Answer), end: make(chan error), ctxDone: make(chan struct{}, 8)}
}

func (f *fakeAssistant) Summary(q Query) (Stream, error) {
	f.queries = append(f.queries, q)
	if f.err != nil {
		return nil, f.err
	}
	return func(ctx context.Context, on func(Answer)) error {
		f.section[0], f.section[1] = q.Section()
		for {
			select {
			case a := <-f.parts:
				on(a)
			case err := <-f.end:
				return err
			case <-ctx.Done():
				f.ctxDone <- struct{}{}
				return ctx.Err()
			}
		}
	}, nil
}

// numberedLines is an Answer.Lines that writes n lines, "answer line 1"…
func numberedLines(n int) func(int) []string {
	return func(int) []string {
		var out []string
		for i := range n {
			out = append(out, "answer line "+strconv.Itoa(i+1))
		}
		return out
	}
}

func summaryHarness(t *testing.T) (*harness, *fakeAssistant) {
	t.Helper()
	h := newHarness(t, fixture(t))
	f := newFakeAssistant()
	h.opt.Assistant = f
	return h, f
}

// await applies background results until cond holds.
func (h *harness) await(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.After(testlimit.Scale() * 5 * time.Second)
	for !cond() {
		select {
		case f := <-h.bg:
			f(h.model)
		case <-deadline:
			t.Fatal("background work did not arrive")
		}
	}
}

// sendAnswer hands a to the stream and applies it.
func (h *harness) sendAnswer(t *testing.T, f *fakeAssistant, a Answer) {
	t.Helper()
	f.parts <- a
	h.await(t, func() bool { return h.sum.answer.About == a.About && h.sum.answer.Thinking == a.Thinking })
}

// cancelled waits until a stream of f saw its context cancelled.
func cancelled(t *testing.T, f *fakeAssistant) {
	t.Helper()
	select {
	case <-f.ctxDone:
	case <-time.After(testlimit.Scale() * 5 * time.Second):
		t.Fatal("the stream was not cancelled")
	}
}

func TestSummaryPanelStreams(t *testing.T) {
	h, f := summaryHarness(t)
	h.keys("]") // to the section "Mapa"
	rows := h.viewH()
	h.keys("s")
	if len(f.queries) != 1 {
		t.Fatalf("queries: %v", f.queries)
	}
	q := f.queries[0]
	if q.Document != h.page.Source || q.Path != h.path {
		t.Errorf("query: path %q, document %d bytes", q.Path, len(q.Document))
	}
	if h.viewH() >= rows {
		t.Errorf("the page keeps %d rows of %d with the panel open", h.viewH(), rows)
	}
	if s := stripEscapes(h.screen()); !strings.Contains(s, "waiting for the local AI") {
		t.Errorf("no waiting state:\n%s", s)
	}
	h.sendAnswer(t, f, Answer{About: "the document", Thinking: true})
	if sec, heading := f.section[0], f.section[1]; heading != "Mapa" || !strings.HasPrefix(sec, "## Mapa\n") ||
		strings.Contains(sec, "filler") {
		t.Errorf("section: heading %q, source %q…", heading, sec[:min(len(sec), 30)])
	}
	if s := stripEscapes(h.screen()); !strings.Contains(s, "Summary of the document · thinking…") {
		t.Errorf("no thinking state:\n%s", s)
	}
	h.sendAnswer(t, f, Answer{About: "the document", Lines: numberedLines(20)})
	s := stripEscapes(h.screen())
	if !strings.Contains(s, "writing…") || !strings.Contains(s, "answer line 1answer") || strings.Contains(s, "answer line 20") {
		t.Errorf("the panel does not show the start of the answer:\n%s", s)
	}

	// the page scrolls and links work while it streams
	top := h.top
	h.keys("j")
	if h.top != top+1 {
		t.Errorf("j: top %d, want %d", h.top, top+1)
	}
	h.keys("tab")
	if h.sel < 0 {
		t.Error("Tab selects no link")
	}
	// J K and the wheel over the panel scroll the answer, not the page
	top = h.top
	h.keys("J", "J", "K")
	h.handle(key{name: "mouse", btn: 65, y: h.viewH() + 1})
	h.handle(key{name: "mouse", btn: 64, y: h.rows - 1}) // the wheel on the status bar scrolls the page
	top -= 3
	if h.sum.top != 4 || h.top != top {
		t.Errorf("panel top %d, page top %d (was %d)", h.sum.top, h.top, top)
	}
	h.handle(key{name: "mouse", btn: 64, y: h.viewH() + 1})
	h.keys("K", "K", "K", "K")
	if h.sum.top != 0 {
		t.Errorf("panel top %d after scrolling back", h.sum.top)
	}
	h.keys("G", "J")
	h.cols = 60 // a resize renders the answer again for the new width
	h.screen()
	if h.sum.cols != 60 || h.sum.top == 0 {
		t.Errorf("after a resize: cols %d, top %d", h.sum.cols, h.sum.top)
	}

	f.end <- nil
	h.await(t, func() bool { return h.sum.done })
	if s := stripEscapes(h.screen()); strings.Contains(s, "writing…") || !strings.Contains(s, "Summary of the document") {
		t.Errorf("finished panel:\n%s", s)
	}
	h.keys("s") // closes it
	if h.sum != nil || h.viewH() != rows {
		t.Error("s does not close the panel")
	}
}

func TestSummaryCancelLeavesNothingRunning(t *testing.T) {
	h, f := summaryHarness(t)
	before := runtime.NumGoroutine()
	h.keys("s")
	h.sendAnswer(t, f, Answer{About: "the document", Lines: numberedLines(2)})
	h.keys("tab", "esc") // Esc closes the panel first, and keeps the selection
	if h.sum != nil || h.sel < 0 {
		t.Fatalf("after Esc: panel %v, selection %d", h.sum != nil, h.sel)
	}
	cancelled(t, f)
	// the process-wide count: no test of this package runs in parallel
	deadline := time.Now().Add(testlimit.Scale() * 5 * time.Second)
	for runtime.NumGoroutine() > before && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if n := runtime.NumGoroutine(); n > before {
		t.Errorf("%d goroutines left behind", n-before)
	}
	// what it sent before it stopped (bg is buffered) changes nothing
	for len(h.bg) > 0 {
		(<-h.bg)(h.model)
	}
	if h.sum != nil || h.msg != "" {
		t.Errorf("a cancelled stream reopened the panel or set %q", h.msg)
	}
}

func TestSummaryClosesWithTheDocument(t *testing.T) {
	h, f := summaryHarness(t)
	h.keys("s")
	h.selectLink(t, "one.md")
	h.keys("enter")
	if h.sum != nil {
		t.Error("the panel stays open on another document")
	}
	cancelled(t, f)
	h.keys("s", "backspace")
	if h.sum != nil {
		t.Error("the panel stays open going back")
	}
	cancelled(t, f)
}

func TestSummaryErrors(t *testing.T) {
	h, f := summaryHarness(t)
	f.err = errors.New("the local AI is off")
	h.keys("s")
	if h.sum != nil || h.msg != "the local AI is off" {
		t.Errorf("Summary error: panel %v, msg %q", h.sum != nil, h.msg)
	}

	// a stream that fails before writing closes the panel
	f.err = nil
	h.keys("s")
	f.end <- errors.New("cannot reach the local AI server")
	h.await(t, func() bool { return h.sum == nil })
	if h.msg != "cannot reach the local AI server" {
		t.Errorf("msg %q", h.msg)
	}

	// one that fails after writing keeps what was written
	h.keys("s")
	h.sendAnswer(t, f, Answer{About: "the document", Lines: numberedLines(1)})
	f.end <- errors.New("the answer reached its length limit")
	h.await(t, func() bool { return h.sum.done })
	if h.msg != "the answer reached its length limit" || !strings.Contains(stripEscapes(h.screen()), "answer line 1") {
		t.Errorf("msg %q, screen:\n%s", h.msg, stripEscapes(h.screen()))
	}

	// a stream that ends without an answer says so
	h.keys("s", "s") // close the finished panel, open another
	f.end <- nil
	h.await(t, func() bool { return h.sum == nil })
	if h.msg != "the local AI wrote no answer" {
		t.Errorf("empty answer: msg %q", h.msg)
	}

	h.page.Source = ""
	h.keys("s")
	if h.sum != nil || !strings.Contains(h.msg, "no Markdown source") {
		t.Errorf("without source: panel %v, msg %q", h.sum != nil, h.msg)
	}
}

func TestSummaryNeedsAnAssistant(t *testing.T) {
	h := newHarness(t, fixture(t))
	top := h.top
	h.keys("s", "J", "K")
	h.handle(key{name: "mouse", btn: 65, y: h.rows - 1}) // the wheel on the status bar still scrolls
	if h.sum != nil || h.msg != "" || h.top != top+3 {
		t.Errorf("without an assistant: panel %v, msg %q, top %d", h.sum != nil, h.msg, h.top)
	}
}

func TestSourceSection(t *testing.T) {
	src := "intro\n\n# One\n\ntext\n\n## Two\n\n```\n# not a heading\n```\n\nTwo b\n-----\n\nmore\n\n" +
		"Three\n=====\n\nlast\n"
	for n, want := range []string{
		"# One\n\ntext\n\n## Two\n\n```\n# not a heading\n```\n\nTwo b\n-----\n\nmore\n\n",
		"## Two\n\n```\n# not a heading\n```\n\n",
		"Two b\n-----\n\nmore\n\n",
		"Three\n=====\n\nlast\n",
		"",
	} {
		if got := sourceSection(src, n); got != want {
			t.Errorf("section %d = %q, want %q", n, got, want)
		}
	}
	for src, want := range map[string]string{
		"# Only":                            "# Only",          // no newline
		"---\ntitle: x\n---\n# A\n":         "# A\n",           // front matter is not a heading
		"---\nno colon\n---\n# A\n":         "no colon\n---\n", // a rule after a setext text
		"# A\n---\n# B\n":                   "# A\n---\n",      // "---" after a heading is a rule
		"T\n===\n===\n# Next\n":             "T\n===\n===\n",
		"---\r\nk: v\r\n...\r\nText\n===\n": "Text\n===\n",
	} {
		if got := sourceSection(src, 0); got != want {
			t.Errorf("first section of %q = %q, want %q", src, got, want)
		}
	}
}
