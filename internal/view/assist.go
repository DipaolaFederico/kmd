package view

import (
	"context"
	"errors"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/DipaolaFederico/kmd/internal/render"
	"github.com/DipaolaFederico/kmd/internal/styled"
)

// The assistant's panel shows, under the page, what the experimental local
// AI writes about the document on screen while it streams in: a summary
// (s), the answer to a question typed in the status bar (a) or the
// description of an image (i). The page above keeps scrolling and its
// links keep working. Options.Assistant is nil in the default build, where
// s, a and i do nothing (docs/experimental/ai.md).

// maxQuestion caps the question typed after a, in characters: 256 are at
// most 1 KiB of UTF-8, all of which internal/ai sends.
const maxQuestion = 256

// Assistant is the viewer's way into the experimental local AI.
type Assistant interface {
	// Ask prepares the answer to q: a summary, the answer to q.Question
	// or the description of q.Image. It returns at once, on the viewer's
	// loop: an error when there can be none (the AI is off, its
	// configuration is wrong), else the stream, which the viewer runs in
	// the background.
	Ask(q Query) (Stream, error)
}

// Stream writes the answer, calling on each time it has grown, until it is
// complete, fails or ctx is cancelled; cancelling must leave nothing
// running or connected once it returns.
type Stream func(ctx context.Context, on func(Answer)) error

// Query is what the viewer asks about: the page on screen.
type Query struct {
	Path     string // the page's file ("" = the documents kmd started with)
	Document string // Page.Source
	// Section is the section at the top of the screen, or the one chosen
	// in the outline (nil above the first heading): what to send when
	// Document is too long, or always with OnlySection.
	Section *SectionRef
	// OnlySection asks about Section even when Document fits: the user
	// chose the section in the outline.
	OnlySection bool
	// Question is what the user asked; "" asks for a summary.
	Question string
	// Image, when set, asks for a description of that image instead: the
	// other fields but Path do not matter then.
	Image *render.ImageRef
}

// SectionRef names a section of Query.Document by its heading: the text,
// as in Page.Headings, and how many headings before it there have the same
// text. Not by its index: a page of several documents joins their sources,
// which parsed again need not give the same headings (front matter not at
// the start, a fence left open).
type SectionRef struct {
	Heading string
	Nth     int
}

// Answer is what the assistant has written so far.
type Answer struct {
	About    string // what the answer is about: "the document", a section
	Thinking bool   // the model is reasoning and has not started its answer
	// Lines renders the answer for a panel cols wide, safe to print; nil
	// until there is one. The viewer calls it in the stream's goroutine,
	// and on its loop only after a resize.
	Lines func(cols int) []string
}

// panelKind says what the panel shows.
type panelKind int

const (
	summaryPanel  panelKind = iota // s
	questionPanel                  // a
	imagePanel                     // i
)

// panel is the state of the assistant's panel.
type panel struct {
	// cancel stops the stream, task the results it still sends: one
	// already on its way must not reach a panel opened since
	cancel  context.CancelFunc
	task    *task
	kind    panelKind
	subject string // the question, or the image's name; "" for a summary
	answer  Answer
	done    bool
	start   time.Time     // when it was asked
	took    time.Duration // from start until the loop learnt the stream ended
	frame   int           // of the spinner, one more every spinFrame

	lines []string // answer.Lines for cols
	cols  int
	top   int // first line shown
}

// toggleSummary opens a summary in the panel or, when it shows one
// already, closes it.
func (m *model) toggleSummary() {
	if m.panel != nil && m.panel.kind == summaryPanel {
		m.closePanel()
		return
	}
	m.summarise(-1)
}

// summarise asks for a summary of the page or, when at is not -1, of the
// section of heading at (s in the outline).
func (m *model) summarise(at int) {
	if m.page.Source == "" {
		m.msg = "no Markdown source to summarise here"
		return
	}
	m.askAbout("", at)
}

// openAsk opens the prompt for a question about the page (a) or, when at
// is not -1, about the section of heading at (a in the outline).
func (m *model) openAsk(at int) {
	if m.page.Source == "" {
		m.msg = "no Markdown source to ask about here"
		return
	}
	m.prompt, m.input, m.askAt = askPrompt, nil, at
}

// askAbout asks the assistant about the page on screen, which has a
// source, for a summary when question is "", and shows the answer in the
// panel: about the section of heading at, or with at -1 about the page,
// whose section on screen is sent when the page is too long.
func (m *model) askAbout(question string, at int) {
	q := Query{Path: m.path, Document: m.page.Source, Question: question, Section: m.sectionRef(m.section())}
	if at >= 0 && at < len(m.page.Headings) { // a page reloaded while the question was typed may have lost it
		q.Section, q.OnlySection = m.sectionRef(at), true
	}
	run, err := m.opt.Assistant.Ask(q)
	if err != nil {
		m.msg = errText(err)
		return
	}
	kind := questionPanel
	if question == "" {
		kind = summaryPanel
	}
	m.openPanel(&panel{kind: kind, subject: question}, run)
}

// sectionRef names the section of heading i of the page, nil for -1.
func (m *model) sectionRef(i int) *SectionRef {
	if i < 0 {
		return nil
	}
	ref := &SectionRef{Heading: m.page.Headings[i].Text}
	for _, h := range m.page.Headings[:i] {
		if h.Text == ref.Heading {
			ref.Nth++
		}
	}
	return ref
}

// describeImage asks the assistant to describe the image of the selected
// link or, without one, the first image on screen (i).
func (m *model) describeImage() {
	ref, ok := m.imageOnScreen()
	if !ok {
		m.msg = "no image on screen"
		return
	}
	run, err := m.opt.Assistant.Ask(Query{Path: m.path, Image: &ref})
	if err != nil {
		m.msg = errText(err)
		return
	}
	m.openPanel(&panel{kind: imagePanel, subject: imageName(ref)}, run)
}

// imageOnScreen returns the image in the block of the selected link, else
// the first image whose block is on screen. ImageRefs are in the order of
// the page's lines.
func (m *model) imageOnScreen() (render.ImageRef, bool) {
	refs := m.page.ImageRefs
	if m.visible(m.sel) {
		line := m.page.Links[m.sel].Spans[0].Line
		for _, r := range refs {
			if r.Start <= line && line <= r.End {
				return r, true
			}
		}
	}
	bottom := m.top + m.viewH() - 1
	for _, r := range refs {
		if r.End >= m.top && r.Start <= bottom {
			return r, true
		}
	}
	return render.ImageRef{}, false
}

// imageName names an image in the panel's title: its alt text, else its
// file's name (a data: URI is all payload).
func imageName(r render.ImageRef) string {
	switch {
	case strings.TrimSpace(r.Alt) != "":
		return r.Alt
	case strings.HasPrefix(strings.ToLower(strings.TrimSpace(r.Src)), "data:"):
		return "inline image"
	}
	return path.Base(strings.ReplaceAll(r.Src, `\`, "/"))
}

// openPanel shows panel s, which says what it is about, in place of what
// the panel held, and runs the stream in the background, where the answer
// is also rendered, for the width the terminal has now.
func (m *model) openPanel(s *panel, run Stream) {
	m.closePanel()
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel, s.task, s.cols, s.start = cancel, newTask(), m.cols, m.now()
	m.panel = s
	m.scroll(0) // the page is shorter now
	t, bg, cols := s.task, m.bg, m.cols
	go animate(ctx, s, bg)
	go func() {
		defer cancel() // the stream is over: stops animate
		err := run(ctx, func(a Answer) {
			var lines []string
			if a.Lines != nil {
				lines = a.Lines(cols)
			}
			t.send(bg, func(m *model) {
				if m.panel == s {
					s.answer, s.lines, s.cols = a, lines, cols
				}
			})
		})
		t.send(bg, func(m *model) {
			if m.panel == s {
				m.endPanel(err)
			}
		})
	}()
}

// spinFrame paces the spinner and the seconds in the panel's title while
// the answer streams: each frame redraws the screen, which takes well under
// a millisecond with the page already rendered.
const spinFrame = 100 * time.Millisecond

var spinner = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// animate turns the spinner of panel s, and so redraws the screen, every
// spinFrame until ctx is done: the title moves even while the model
// reasons without a word.
func animate(ctx context.Context, s *panel, bg chan<- func(*model)) {
	tick := time.NewTicker(spinFrame)
	defer tick.Stop()
	for {
		select {
		case <-tick.C:
			if !s.task.send(bg, func(m *model) {
				if m.panel == s {
					s.frame++
				}
			}) {
				return
			}
		case <-ctx.Done():
			return
		}
	}
}

// endPanel records how the stream ended. An error goes to the status
// bar; a panel left without an answer closes.
func (m *model) endPanel(err error) {
	m.panel.done = true
	m.panel.took = m.now().Sub(m.panel.start)
	switch {
	case errors.Is(err, context.Canceled):
		return
	case err != nil:
		m.msg = errText(err)
	case m.panel.answer.Lines == nil:
		m.msg = "the local AI wrote no answer"
	}
	if m.panel.answer.Lines == nil {
		m.closePanel()
	}
}

// closePanel closes the panel and cancels its stream.
func (m *model) closePanel() {
	if m.panel != nil {
		m.panel.cancel()
		m.panel.task.cancel()
		m.panel = nil
	}
}

// panelRows is the height of the panel, its title included: 0 when
// it is closed or covered by the picker. Two fifths of the screen, so the
// page keeps the larger part, but a title and three lines when the screen
// allows, and never the status bar or the page's last row.
func (m *model) panelRows() int {
	if m.panel == nil || m.picking {
		return 0
	}
	return min(max(m.rows*2/5, 4), m.rows-2)
}

// overPanel reports whether screen row y is in the panel.
func (m *model) overPanel(y int) bool {
	return m.panel != nil && y >= m.viewH() && y < m.rows-1
}

// panelLines are the answer's lines for the terminal's width: rendered
// again here only after a resize.
func (m *model) panelLines() []string {
	s := m.panel
	if s.cols != m.cols {
		s.lines, s.cols = nil, m.cols
		if s.answer.Lines != nil {
			s.lines = s.answer.Lines(m.cols)
		}
	}
	return s.lines
}

// scrollPanel scrolls the panel, if open, by d lines.
func (m *model) scrollPanel(d int) {
	if m.panel == nil {
		return
	}
	rows := m.panelRows() - 1
	m.panel.top = min(max(m.panel.top+d, 0), max(len(m.panelLines())-rows, 0))
}

// drawPanel paints the panel between the page and the status bar.
func (m *model) drawPanel(b *strings.Builder) {
	rows := m.panelRows()
	if rows == 0 {
		return
	}
	s, row := m.panel, m.viewH()
	m.scrollPanel(0) // keep top in range: the panel or the answer changed size
	lines := m.panelLines()
	state := s.state(m.now())
	hint := " J K scroll · Esc close "
	// a long question gives way, so the state stays in sight
	room := m.cols - styled.Width(hint) - 2
	title := " " + clip(s.title(), max(room-styled.Width(state)-1, 4)) + state
	title = clip(title, max(room, 4)) + " "
	moveTo(b, row, 0)
	b.WriteString(m.opt.Bar + title + strings.Repeat("─", max(m.cols-styled.Width(title)-styled.Width(hint), 0)) + hint + reset)
	for y := 1; y < rows; y++ {
		moveTo(b, row+y, 0)
		if i := s.top + y - 1; i < len(lines) {
			b.WriteString(lines[i])
		}
		b.WriteString(reset + "\x1b[K")
	}
}

// state says how far the answer has come at now: a spinner, what the
// assistant is doing and the seconds since it was asked while it streams,
// how long it took once done. It reads lines as panelLines left them.
func (s *panel) state(now time.Time) string {
	if s.done {
		return " · " + secondsText(s.took)
	}
	what := "writing…"
	switch {
	case s.lines == nil && s.answer.Thinking:
		what = "thinking…"
	case s.lines == nil:
		what = "waiting for the local AI…"
	}
	return " · " + spinner[s.frame%len(spinner)] + " " + what + " " + secondsText(now.Sub(s.start))
}

func secondsText(d time.Duration) string { return strconv.Itoa(int(d/time.Second)) + " s" }

// title names what the panel shows: the summary or the question, and
// what it is about once the assistant has said.
func (s *panel) title() string {
	switch {
	case s.kind == imagePanel:
		return "Image: " + s.subject
	case s.kind == summaryPanel && s.answer.About == "":
		return "Summary"
	case s.kind == summaryPanel:
		return "Summary of " + s.answer.About
	case s.answer.About == "":
		return s.subject
	default:
		return s.subject + " · about " + s.answer.About
	}
}
