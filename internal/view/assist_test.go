package view

import (
	"context"
	"errors"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DipaolaFederico/kmd/internal/render"
	"github.com/DipaolaFederico/kmd/internal/testlimit"
)

// fakeAssistant streams the answers the test sends on parts, then ends
// with the error sent on end; it records the queries it got.
type fakeAssistant struct {
	queries []Query
	err     error // returned by Ask
	parts   chan Answer
	end     chan error
	ctxDone chan struct{} // receives once per stream that saw its context cancelled
	mu      sync.Mutex    // guards section: a cancelled stream may still run beside the next
	section [2]string     // what Query.Section returned, read by the stream
}

func newFakeAssistant() *fakeAssistant {
	return &fakeAssistant{parts: make(chan Answer), end: make(chan error), ctxDone: make(chan struct{}, 8)}
}

func (f *fakeAssistant) Ask(q Query) (Stream, error) {
	f.queries = append(f.queries, q)
	if f.err != nil {
		return nil, f.err
	}
	return func(ctx context.Context, on func(Answer)) error {
		if q.Section != nil { // nil for an image
			src, heading := q.Section()
			f.mu.Lock()
			f.section = [2]string{src, heading}
			f.mu.Unlock()
		}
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

func assistHarness(t *testing.T) (*harness, *fakeAssistant) {
	t.Helper()
	h := newHarness(t, fixture(t))
	asked := time.Now()
	h.now = func() time.Time { return asked } // the panel's seconds stay at 0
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
	h.await(t, func() bool { return h.panel.answer.About == a.About && h.panel.answer.Thinking == a.Thinking })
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
	h, f := assistHarness(t)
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
	f.mu.Lock()
	sec, heading := f.section[0], f.section[1]
	f.mu.Unlock()
	if heading != "Mapa" || !strings.HasPrefix(sec, "## Mapa\n") ||
		strings.Contains(sec, "filler") {
		t.Errorf("section: heading %q, source %q…", heading, sec[:min(len(sec), 30)])
	}
	if s := stripEscapes(h.screen()); !strings.Contains(s, " Summary of the document · ") || !strings.Contains(s, " thinking… 0 s ─") {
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
	if h.panel.top != 4 || h.top != top {
		t.Errorf("panel top %d, page top %d (was %d)", h.panel.top, h.top, top)
	}
	h.handle(key{name: "mouse", btn: 64, y: h.viewH() + 1})
	h.keys("K", "K", "K", "K")
	if h.panel.top != 0 {
		t.Errorf("panel top %d after scrolling back", h.panel.top)
	}
	h.keys("G", "J")
	h.cols = 60 // a resize renders the answer again for the new width
	h.screen()
	if h.panel.cols != 60 || h.panel.top == 0 {
		t.Errorf("after a resize: cols %d, top %d", h.panel.cols, h.panel.top)
	}

	f.end <- nil
	h.await(t, func() bool { return h.panel.done })
	if s := stripEscapes(h.screen()); strings.Contains(s, "writing…") || !strings.Contains(s, "Summary of the document") {
		t.Errorf("finished panel:\n%s", s)
	}
	h.keys("s") // closes it
	if h.panel != nil || h.viewH() != rows {
		t.Error("s does not close the panel")
	}
}

// While the answer streams, the title shows a spinner and the seconds
// since it was asked, redrawn every frame even when nothing arrives; once
// done, how long it took.
func TestPanelShowsProgress(t *testing.T) {
	h, f := assistHarness(t)
	h.keys("s")
	select { // a frame, with no answer yet
	case fn := <-h.bg:
		fn(h.model)
	case <-time.After(testlimit.Scale() * 5 * time.Second):
		t.Fatal("no frame while waiting for the answer")
	}
	if h.panel.frame != 1 {
		t.Errorf("the frame turned the spinner to %d", h.panel.frame)
	}
	asked := h.panel.start
	h.now = func() time.Time { return asked.Add(12*time.Second + 900*time.Millisecond) }
	h.panel.frame = 13
	if s := stripEscapes(h.screen()); !strings.Contains(s, " Summary · ⠸ waiting for the local AI… 12 s ─") {
		t.Errorf("no progress after 12 s:\n%s", s)
	}
	h.sendAnswer(t, f, Answer{About: "the document", Lines: numberedLines(1)})
	f.end <- nil
	h.await(t, func() bool { return h.panel.done })
	if s := stripEscapes(h.screen()); !strings.Contains(s, "Summary of the document · 12 s ─") {
		t.Errorf("the finished panel does not say how long it took:\n%s", s)
	}
}

func TestSummaryCancelLeavesNothingRunning(t *testing.T) {
	h, f := assistHarness(t)
	before := runtime.NumGoroutine()
	h.keys("s")
	h.sendAnswer(t, f, Answer{About: "the document", Lines: numberedLines(2)})
	h.keys("tab", "esc") // Esc closes the panel first, and keeps the selection
	if h.panel != nil || h.sel < 0 {
		t.Fatalf("after Esc: panel %v, selection %d", h.panel != nil, h.sel)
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
	if h.panel != nil || h.msg != "" {
		t.Errorf("a cancelled stream reopened the panel or set %q", h.msg)
	}
}

func TestSummaryClosesWithTheDocument(t *testing.T) {
	h, f := assistHarness(t)
	h.keys("s")
	h.selectLink(t, "one.md")
	h.keys("enter")
	if h.panel != nil {
		t.Error("the panel stays open on another document")
	}
	cancelled(t, f)
	h.keys("s", "backspace")
	if h.panel != nil {
		t.Error("the panel stays open going back")
	}
	cancelled(t, f)
}

func TestSummaryErrors(t *testing.T) {
	h, f := assistHarness(t)
	f.err = errors.New("the local AI is off")
	h.keys("s")
	if h.panel != nil || h.msg != "the local AI is off" {
		t.Errorf("Ask error: panel %v, msg %q", h.panel != nil, h.msg)
	}

	// a stream that fails before writing closes the panel
	f.err = nil
	h.keys("s")
	f.end <- errors.New("cannot reach the local AI server")
	h.await(t, func() bool { return h.panel == nil })
	if h.msg != "cannot reach the local AI server" {
		t.Errorf("msg %q", h.msg)
	}

	// one that fails after writing keeps what was written
	h.keys("s")
	h.sendAnswer(t, f, Answer{About: "the document", Lines: numberedLines(1)})
	f.end <- errors.New("the answer reached its length limit")
	h.await(t, func() bool { return h.panel.done })
	if h.msg != "the answer reached its length limit" || !strings.Contains(stripEscapes(h.screen()), "answer line 1") {
		t.Errorf("msg %q, screen:\n%s", h.msg, stripEscapes(h.screen()))
	}

	// a stream that ends without an answer says so
	h.keys("s", "s") // close the finished panel, open another
	f.end <- nil
	h.await(t, func() bool { return h.panel == nil })
	if h.msg != "the local AI wrote no answer" {
		t.Errorf("empty answer: msg %q", h.msg)
	}

	h.page.Source = ""
	h.keys("s")
	if h.panel != nil || !strings.Contains(h.msg, "no Markdown source") {
		t.Errorf("without source: panel %v, msg %q", h.panel != nil, h.msg)
	}
}

func TestSummaryNeedsAnAssistant(t *testing.T) {
	h := newHarness(t, fixture(t))
	top := h.top
	h.keys("s", "J", "K")
	h.handle(key{name: "mouse", btn: 65, y: h.rows - 1}) // the wheel on the status bar still scrolls
	if h.panel != nil || h.msg != "" || h.top != top+3 {
		t.Errorf("without an assistant: panel %v, msg %q, top %d", h.panel != nil, h.msg, h.top)
	}
}

func TestAskPanelStreams(t *testing.T) {
	h, f := assistHarness(t)
	h.keys("a")
	h.typeText("Qué es?")
	if s := stripEscapes(h.screen()); !strings.Contains(s, "Ask: Qué es?") {
		t.Errorf("the prompt is not in the status bar:\n%s", s)
	}
	h.keys("enter")
	if len(f.queries) != 1 || f.queries[0].Question != "Qué es?" || f.queries[0].Document != h.page.Source {
		t.Fatalf("queries: %+v", f.queries)
	}
	if h.prompt != "" || h.panel == nil {
		t.Fatalf("after Enter: prompt %q, panel %v", h.prompt, h.panel != nil)
	}
	if s := stripEscapes(h.screen()); !strings.Contains(s, " Qué es? · ") || !strings.Contains(s, " waiting for the local AI… 0 s ─") {
		t.Errorf("no waiting state:\n%s", s)
	}
	h.sendAnswer(t, f, Answer{About: "the document", Lines: numberedLines(3)})
	if s := stripEscapes(h.screen()); !strings.Contains(s, " Qué es? · about the document · ") || !strings.Contains(s, " writing… 0 s ─") ||
		!strings.Contains(s, "answer line 1") {
		t.Errorf("the answer is not in the panel:\n%s", s)
	}

	// a follow-up replaces the answer and cancels the stream still running
	h.keys("a")
	h.typeText("y?")
	h.keys("enter")
	cancelled(t, f)
	if len(f.queries) != 2 || f.queries[1].Question != "y?" || h.panel.subject != "y?" || h.panel.answer.Lines != nil {
		t.Fatalf("follow-up: queries %+v, panel %+v", f.queries, h.panel)
	}
	// s asks for a summary in its place, and s again closes it
	h.keys("s")
	cancelled(t, f)
	if len(f.queries) != 3 || f.queries[2].Question != "" || h.panel == nil || h.panel.kind != summaryPanel {
		t.Fatalf("s over an answer: queries %+v", f.queries)
	}
	h.keys("s")
	cancelled(t, f)
	if h.panel != nil {
		t.Error("s does not close the summary")
	}
}

// In the outline, s and a ask about the section under the cursor, though
// the document would fit, and close the outline.
func TestOutlineAsksAboutASection(t *testing.T) {
	h, f := assistHarness(t)
	h.keys("t", "j", "s") // the outline opens on "Index"; j moves to "Mapa"
	if h.outline || len(f.queries) != 1 || !f.queries[0].OnlySection || f.queries[0].Question != "" || h.panel.kind != summaryPanel {
		t.Fatalf("s in the outline: outline %v, queries %+v", h.outline, f.queries)
	}
	h.sendAnswer(t, f, Answer{About: "“Mapa”"})
	f.mu.Lock()
	sec, heading := f.section[0], f.section[1]
	f.mu.Unlock()
	if heading != "Mapa" || !strings.HasPrefix(sec, "## Mapa\n") {
		t.Errorf("section: heading %q, source %q…", heading, sec[:min(len(sec), 30)])
	}

	h.keys("t", "a")
	h.typeText("Dónde?")
	h.keys("enter")
	cancelled(t, f)
	if h.outline || len(f.queries) != 2 || !f.queries[1].OnlySection || f.queries[1].Question != "Dónde?" {
		t.Fatalf("a in the outline: outline %v, queries %+v", h.outline, f.queries)
	}
	// a on the page asks about the document again
	h.keys("a")
	h.typeText("Y?")
	h.keys("enter")
	cancelled(t, f)
	if len(f.queries) != 3 || f.queries[2].OnlySection {
		t.Fatalf("a on the page: queries %+v", f.queries)
	}
}

// Without an assistant, s and a in the outline do nothing.
func TestOutlineWithoutAnAssistant(t *testing.T) {
	h := newHarness(t, fixture(t))
	h.keys("t", "s", "a")
	if !h.outline || h.panel != nil || h.prompt != "" {
		t.Errorf("outline %v, panel %v, prompt %q", h.outline, h.panel != nil, h.prompt)
	}
}

func TestAskPrompt(t *testing.T) {
	h, f := assistHarness(t)
	h.keys("a")
	h.typeText("never sent")
	h.keys("esc")
	h.keys("a", " ", "enter") // a blank question asks nothing
	if len(f.queries) != 0 || h.prompt != "" || h.panel != nil {
		t.Fatalf("Esc or a blank question: queries %+v, prompt %q", f.queries, h.prompt)
	}
	h.keys("a")
	h.typeText(strings.Repeat("é", maxQuestion+10))
	if len(h.input) != maxQuestion {
		t.Errorf("the question is %d characters, want at most %d", len(h.input), maxQuestion)
	}
	h.keys("esc")
	h.keys("a")
	h.typeText(strings.Repeat("long question ", 20))
	h.keys("enter")
	if s := stripEscapes(h.screen()); !strings.Contains(s, "… · ") || !strings.Contains(s, " waiting for the local AI… 0 s ─") {
		t.Errorf("a long question hides the panel's state:\n%s", s)
	}
	h.keys("esc")
	cancelled(t, f)
	// keys typed in the prompt do not act on the page
	top := h.top
	h.keys("a", "j", "q", "s", "esc")
	if h.top != top || h.quit || h.panel != nil {
		t.Errorf("keys in the prompt reached the page: top %d, quit %v", h.top, h.quit)
	}

	f.err = errors.New("the local AI is off")
	h.keys("a", "x", "enter")
	if h.panel != nil || h.msg != "the local AI is off" {
		t.Errorf("Ask error: panel %v, msg %q", h.panel != nil, h.msg)
	}
	h.page.Source = ""
	h.keys("a")
	if h.prompt != "" || !strings.Contains(h.msg, "no Markdown source") {
		t.Errorf("without source: prompt %q, msg %q", h.prompt, h.msg)
	}

	h = newHarness(t, fixture(t)) // without an assistant, a does nothing
	h.keys("a")
	if h.prompt != "" || h.msg != "" {
		t.Errorf("without an assistant: prompt %q, msg %q", h.prompt, h.msg)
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
		if got := SourceSection(src, n); got != want {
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
		if got := SourceSection(src, 0); got != want {
			t.Errorf("first section of %q = %q, want %q", src, got, want)
		}
	}
}

// imagePage is a page of 60 lines with images on lines 5, 30–34 (inside
// a link on line 32) and 50.
func imagePage() *Page {
	lines := make([]string, 60)
	for i := range lines {
		lines[i] = "line " + strconv.Itoa(i)
	}
	return &Page{
		Lines:  lines,
		Source: "# Doc\n",
		Links:  []render.Link{{Href: "https://example.com", Spans: []render.Span{{Line: 32, Col: 2, Width: 4, Text: "link"}}}},
		ImageRefs: []render.ImageRef{
			{Src: "first.png", Alt: "First", Start: 5, End: 5},
			{Src: "dir/second.png", Start: 30, End: 34},
			{Src: "data:image/png;base64,AAAA", Start: 50, End: 50},
		},
	}
}

func TestDescribeImage(t *testing.T) {
	h, f := assistHarness(t)
	h.setPage(imagePage())
	for _, tc := range []struct {
		top   int
		keys  []string
		src   string
		title string
	}{
		{0, nil, "first.png", "Image: First"},                       // the first on screen
		{33, nil, "dir/second.png", "Image: second.png"},            // its block is partly on screen
		{0, []string{"tab"}, "dir/second.png", "Image: second.png"}, // the selected link is in its block
		{41, nil, "data:image/png;base64,AAAA", "Image: inline image"},
	} {
		h.closePanel()
		h.top, h.sel = tc.top, -1
		h.keys(tc.keys...)
		h.keys("i")
		q := f.queries[len(f.queries)-1]
		if q.Image == nil || q.Image.Src != tc.src || q.Path != h.path {
			t.Errorf("%v: query %+v", tc.keys, q)
			continue
		}
		if s := stripEscapes(h.screen()); !strings.Contains(s, tc.title) {
			t.Errorf("%v: no title %q:\n%s", tc.keys, tc.title, s)
		}
		h.closePanel()
		cancelled(t, f)
	}
}

// s over a description asks for a summary instead, as over an answer.
func TestSummaryOverADescription(t *testing.T) {
	h, f := assistHarness(t)
	h.setPage(imagePage())
	h.keys("i", "s")
	if len(f.queries) != 2 || f.queries[1].Image != nil || h.panel == nil || h.panel.kind != summaryPanel {
		t.Errorf("queries %+v, panel %+v", f.queries, h.panel)
	}
	cancelled(t, f) // the description's stream
}

func TestDescribeImageNone(t *testing.T) {
	h, f := assistHarness(t)
	h.setPage(&Page{Lines: []string{"no images here"}})
	h.keys("i")
	if len(f.queries) != 0 || h.panel != nil || h.msg != "no image on screen" {
		t.Errorf("queries %v, panel %v, message %q", f.queries, h.panel, h.msg)
	}
	f.err = errors.New("the AI is off")
	h.setPage(imagePage())
	h.keys("i")
	if h.panel != nil || h.msg != "the AI is off" {
		t.Errorf("panel %v, message %q", h.panel, h.msg)
	}
}
