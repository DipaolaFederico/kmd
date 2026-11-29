package view

import (
	"context"
	"errors"
	"strings"

	"github.com/DipaolaFederico/kmd/internal/styled"
)

// The summary panel (s) shows, under the page, what the experimental local
// AI writes about the document on screen while it streams in; the page
// above keeps scrolling and its links keep working. Options.Assistant is
// nil in the default build, where s does nothing (docs/experimental/ai.md).

// Assistant is the viewer's way into the experimental local AI.
type Assistant interface {
	// Summary prepares a summary of q. It returns at once: an error when
	// there can be none (the AI is off, its configuration is wrong), else
	// the stream, which the viewer runs in the background.
	Summary(q Query) (Stream, error)
}

// Stream writes the answer, calling on each time it has grown, until it is
// complete, fails or ctx is cancelled; cancelling must leave nothing
// running or connected once it returns.
type Stream func(ctx context.Context, on func(Answer)) error

// Query is what the viewer asks about: the page on screen.
type Query struct {
	Path     string // the page's file ("" = the documents kmd started with)
	Document string // Page.Source
	// Section is the source of the section at the top of the screen and
	// Heading its title (both "" before the first heading or when the
	// source is unknown): what to summarise when Document is too long.
	Section, Heading string
}

// Answer is what the assistant has written so far.
type Answer struct {
	About    string // what is summarised, for the panel's title
	Thinking bool   // the model is reasoning and has not started its answer
	// Lines renders the answer for a panel cols wide, safe to print; nil
	// until there is one.
	Lines func(cols int) []string
}

// summary is the panel's state.
type summary struct {
	task   *task
	cancel context.CancelFunc
	answer Answer
	done   bool

	lines []string // answer.Lines for cols, rendered when drawn
	cols  int
	stale bool // answer changed since lines were rendered
	top   int  // first line shown
}

// toggleSummary opens the summary panel, or closes it.
func (m *model) toggleSummary() {
	if m.sum != nil {
		m.closeSummary()
		return
	}
	if m.page.Source == "" {
		m.msg = "no Markdown source to summarise here"
		return
	}
	q := Query{Path: m.path, Document: m.page.Source}
	if i := m.section(); i >= 0 {
		q.Section, q.Heading = sourceSection(m.page.Source, i), m.page.Headings[i].Text
	}
	run, err := m.opt.Assistant.Summary(q)
	if err != nil {
		m.msg = errText(err)
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &summary{task: newTask(), cancel: cancel}
	m.sum = s
	m.scroll(0) // the page is shorter now
	t, bg := s.task, m.bg
	go func() {
		err := run(ctx, func(a Answer) {
			t.send(bg, func(m *model) {
				if m.sum == s {
					s.answer, s.stale = a, true
				}
			})
		})
		t.send(bg, func(m *model) {
			if m.sum == s {
				m.endSummary(err)
			}
		})
	}()
}

// endSummary records how the stream ended. An error goes to the status
// bar, and closes the panel if nothing was written.
func (m *model) endSummary(err error) {
	m.sum.done = true
	if err == nil || errors.Is(err, context.Canceled) {
		return
	}
	m.msg = errText(err)
	if m.sum.answer.Lines == nil {
		m.closeSummary()
	}
}

// closeSummary closes the panel and cancels its stream.
func (m *model) closeSummary() {
	if m.sum != nil {
		m.sum.cancel()
		m.sum.task.cancel()
		m.sum = nil
	}
}

// panelRows is the height of the summary panel, its title included: 0 when
// it is closed or covered by the picker.
func (m *model) panelRows() int {
	if m.sum == nil || m.picking {
		return 0
	}
	return min(max(m.rows*2/5, 4), m.rows-2)
}

// summaryLines are the answer's lines for the terminal's width.
func (m *model) summaryLines() []string {
	s := m.sum
	if s.stale || s.cols != m.cols {
		s.lines, s.cols, s.stale = nil, m.cols, false
		if s.answer.Lines != nil {
			s.lines = s.answer.Lines(m.cols)
		}
	}
	return s.lines
}

// scrollSummary scrolls the panel, if open, by d lines.
func (m *model) scrollSummary(d int) {
	if m.sum == nil {
		return
	}
	rows := m.panelRows() - 1
	m.sum.top = min(max(m.sum.top+d, 0), max(len(m.summaryLines())-rows, 0))
}

// drawSummary paints the panel between the page and the status bar.
func (m *model) drawSummary(b *strings.Builder) {
	rows := m.panelRows()
	if rows == 0 {
		return
	}
	s, row := m.sum, m.viewH()
	lines := m.summaryLines()
	m.scrollSummary(0) // the panel or the answer changed size
	title := " Summary of " + s.answer.About
	switch {
	case !s.done && lines == nil && s.answer.Thinking:
		title += " · thinking…"
	case !s.done && lines == nil:
		title += " · waiting for the local AI…"
	case !s.done:
		title += " · writing…"
	}
	hint := " J K scroll · Esc close "
	title = clip(title, max(m.cols-styled.Width(hint)-2, 4)) + " "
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

// sourceSection returns the source of the n-th heading's section (0-based,
// in the order of Page.Headings): from the heading to the next one of the
// same or a higher level, or "" when the source has no n-th heading.
func sourceSection(src string, n int) string {
	var hs headingScanner
	data := []byte(src) // the scanner reads bytes, like the text search
	start, level, seen := -1, 0, 0
	for pos, prevPos := 0, 0; pos < len(data); {
		end := len(data)
		if i := strings.IndexByte(src[pos:], '\n'); i >= 0 {
			end = pos + i
		}
		if h, ok := hs.next(data[pos:end]); ok {
			at := pos
			if h.setext {
				at = prevPos
			}
			switch {
			case start >= 0 && h.level <= level:
				return src[start:at]
			case start < 0 && seen == n:
				start, level = at, h.level
			}
			seen++
		}
		prevPos, pos = pos, end+1
	}
	if start < 0 {
		return ""
	}
	return src[start:]
}
