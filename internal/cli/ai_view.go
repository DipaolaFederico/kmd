//go:build kmdai

package cli

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/DipaolaFederico/kmd/internal/ai"
	"github.com/DipaolaFederico/kmd/internal/md"
	"github.com/DipaolaFederico/kmd/internal/render"
	"github.com/DipaolaFederico/kmd/internal/view"
)

var errAIOff = errors.New("the AI is off: set ai = on in the config file — see kmd --ai-setup")

var errNoSection = errors.New("cannot find the section in the document's source")

var errNoVision = errors.New("the local AI's model does not accept images (see kmd --ai-check)")

// redrawEvery bounds how often the growing answer is handed to the viewer,
// which renders it again whole each time.
const redrawEvery = 100 * time.Millisecond

// attachAI gives the viewer the experimental assistant. Answers about a
// page are rendered like it: s's settings, and links resolved as its
// document's when it shows one.
func attachAI(opt *view.Options, o options, s settings, start string) {
	a := &assistant{err: errAIOff, settings: s, files: func(path string) []string {
		return pageOptions(o, start, path).files
	}}
	if s.ai.on {
		a.client, a.err = ai.New(s.ai.Config)
	}
	opt.Assistant = a
}

// assistant summarises the viewer's pages, and answers questions about
// them, with the local AI server.
type assistant struct {
	client   *ai.Client
	err      error // why there is no client: the AI is off, or misconfigured
	settings settings
	files    func(path string) []string // the documents of the page at path
}

// Ask summarises, or answers q.Question about, the whole document when it
// fits in a request and q.OnlySection is not set, else the section on
// screen or chosen (or the document cut short, above the first heading).
// Questions about the same text share the request's prefix with each other
// and with its summary, so the server's prompt cache spares a follow-up
// reading the text again.
func (a *assistant) Ask(q view.Query) (view.Stream, error) {
	if a.err != nil {
		return nil, a.err
	}
	opts := a.answerOptions(q.Path)
	if q.Image != nil {
		return a.describe(*q.Image, opts), nil
	}
	return func(ctx context.Context, on func(view.Answer)) error {
		text, about := q.Document, "the document"
		if q.OnlySection || !ai.Fits(text) {
			// parsed here, off the viewer's loop
			switch src, heading := pageSection(text, q.Section, a.settings.mdOpt); {
			case src != "":
				text, about = src, "“"+heading+"”"
			case q.OnlySection:
				return errNoSection
			}
		}
		var req ai.Request
		var truncated bool
		if q.Question == "" {
			req, truncated = ai.Summary(text)
		} else {
			req, truncated = ai.Question(text, q.Question)
		}
		if truncated {
			about += " (its first " + strconv.Itoa(ai.MaxInput>>10) + " KiB)"
		}
		return a.stream(ctx, req, view.Answer{About: about}, opts, on)
	}, nil
}

// pageSection returns the source of the section ref names in the page's
// source src, as the parser cuts it, and its heading's text; "" when src
// has no such section (ref is nil above the first heading).
func pageSection(src string, ref *view.SectionRef, opt md.Options) (string, string) {
	if ref == nil {
		return "", ""
	}
	n := ref.Nth
	for c := md.Parse(src, opt).FirstChild; c != nil; c = c.Next {
		if c.Type == md.Heading && md.PlainText(c) == ref.Heading {
			if n == 0 {
				return md.SectionSource(src, c), ref.Heading
			}
			n--
		}
	}
	return "", ""
}

// describe describes the image ref, read as kmd reads it to draw it. An
// image too large, or a model that does not take images, is refused before
// the request is sent.
func (a *assistant) describe(ref render.ImageRef, opts func(int) render.Options) view.Stream {
	return func(ctx context.Context, on func(view.Answer)) error {
		img, err := ref.Load()
		if err != nil {
			return fmt.Errorf("cannot read the image: %w", err)
		}
		req, err := ai.Description(img.Data(), img.Format())
		if err != nil {
			return err
		}
		// asked each time: the server may have been restarted with another model
		info, err := a.client.Info(ctx)
		if err != nil {
			return err
		}
		if !info.Vision {
			return errNoVision
		}
		return a.stream(ctx, req, view.Answer{}, opts, on)
	}
}

// answerOptions renders an answer about the page at path for a panel cols
// wide, with the links of a single document's page resolved as its own.
func (a *assistant) answerOptions(path string) func(cols int) render.Options {
	name, dir := "", ""
	if files := a.files(path); len(files) == 1 {
		name = files[0]
		dir = docBase(name, name != "-" && isDir(name))
	}
	return func(cols int) render.Options { return viewerSettings(a.settings, cols).docOptions(name, dir) }
}

// stream runs req and hands the answer to on as it grows, at most every
// redrawEvery and once more at the end. Only what can be rendered is kept.
func (a *assistant) stream(ctx context.Context, req ai.Request, ans view.Answer, opts func(int) render.Options, on func(view.Answer)) error {
	on(ans)
	var text answerText
	var last time.Time
	update := func() {
		answer := text.String()
		ans.Thinking = false
		ans.Lines = func(cols int) []string {
			r := ai.RenderAnswer(answer, opts(cols)) // the model's text is hostile
			return strings.Split(strings.Trim(r.Text, "\n"), "\n")
		}
		on(ans)
		last = time.Now()
	}
	err := a.client.Chat(ctx, req, func(d ai.Delta) error {
		switch {
		case d.Content != "" && text.add(d.Content):
			if time.Since(last) >= redrawEvery {
				update()
			}
		case d.Reasoning != "" && text.Len() == 0 && !ans.Thinking:
			ans.Thinking = true
			on(ans)
		}
		return nil
	})
	if text.Len() > 0 {
		update()
	}
	return err
}

// answerText is the answer streamed so far, up to what RenderAnswer
// renders: the rest is dropped.
type answerText struct{ strings.Builder }

// add appends s, unless the text is already as long as RenderAnswer
// renders, and reports whether it did.
func (t *answerText) add(s string) bool {
	if t.Len() >= ai.MaxAnswer {
		return false
	}
	_, _ = t.WriteString(s) // a strings.Builder never fails
	return true
}
