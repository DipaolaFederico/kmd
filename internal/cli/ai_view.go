//go:build kmdai

package cli

import (
	"context"
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/DipaolaFederico/kmd/internal/ai"
	"github.com/DipaolaFederico/kmd/internal/render"
	"github.com/DipaolaFederico/kmd/internal/view"
)

var errAIOff = errors.New("the local AI is off: set ai = on in the config file (kmd --ai-setup)")

// redrawEvery bounds how often the growing answer is handed to the viewer,
// which renders it again whole each time.
const redrawEvery = 100 * time.Millisecond

// attach gives the viewer the experimental assistant, and its pages their
// Markdown source, which the summaries are made from.
func (a aiSettings) attach(opt *view.Options, env Env, o options, s settings, in *sources, start string) {
	as := &assistant{err: errAIOff, answerOptions: func(path string, cols int) render.Options {
		name, dir := pageDoc(pageOptions(o, start, path).files)
		return viewerSettings(s, cols).docOptions(name, dir)
	}}
	if a.on {
		as.client, as.err = ai.New(a.Config)
	}
	opt.Assistant = as
	source := func(path string) string { return pageSource(env, pageOptions(o, start, path), in) }
	if load := opt.Load; load != nil {
		opt.Load = func(path string, cols int) (*view.Page, error) {
			p, err := load(path, cols)
			if err == nil {
				p.Source = source(path)
			}
			return p, err
		}
	}
	if opt.First != nil {
		opt.First.Source = source(start)
	}
}

// pageSource is the Markdown that renderFiles renders for lo, with the
// title it gives each of several documents, so that its headings are the
// page's; "" for a --section, which is not the source of anything.
func pageSource(env Env, lo options, in *sources) string {
	if lo.section != "" {
		return ""
	}
	if len(lo.files) == 1 {
		src, _, err := in.read(lo.files[0], env.Stdin)
		if err != nil {
			return ""
		}
		return src
	}
	var b strings.Builder
	for _, name := range lo.files {
		if src, _, err := in.read(name, env.Stdin); err == nil { // as renderFiles skips it
			b.WriteString("# " + fileTitle(name) + "\n\n" + src + "\n\n")
		}
	}
	return b.String()
}

// pageDoc names the document whose links an answer about the page resolves
// as, and its folder, as loadDoc does; none for several documents.
func pageDoc(files []string) (name, dir string) {
	if len(files) != 1 {
		return "", ""
	}
	switch name = files[0]; {
	case name == "-":
		return name, ""
	case isDir(name):
		return name, name
	}
	return name, filepath.Dir(name)
}

// assistant summarises the viewer's pages with the local AI server.
type assistant struct {
	client *ai.Client
	err    error // why there is no client: the AI is off, or misconfigured
	// answerOptions renders an answer about the page at path like it
	answerOptions func(path string, cols int) render.Options
}

// Summary summarises the whole document when it fits in a request, else
// the section on screen.
func (a *assistant) Summary(q view.Query) (view.Stream, error) {
	if a.err != nil {
		return nil, a.err
	}
	text, about := q.Document, "the document"
	if !ai.Fits(text) && q.Section != "" {
		text, about = q.Section, "“"+q.Heading+"”"
	}
	req, truncated := ai.Summary(text)
	if truncated {
		about += " (its first " + strconv.Itoa(ai.MaxInput>>10) + " KiB)"
	}
	return func(ctx context.Context, on func(view.Answer)) error {
		return a.stream(ctx, req, view.Answer{About: about}, q.Path, on)
	}, nil
}

// stream runs the request and hands the answer to on as it grows, at most
// every redrawEvery and once more at the end.
func (a *assistant) stream(ctx context.Context, req ai.Request, ans view.Answer, path string, on func(view.Answer)) error {
	on(ans)
	var text strings.Builder
	var last time.Time
	update := func() {
		ans.Thinking, ans.Lines = false, a.lines(text.String(), path)
		on(ans)
		last = time.Now()
	}
	err := a.client.Chat(ctx, req, func(d ai.Delta) error {
		switch {
		case d.Content != "":
			text.WriteString(d.Content)
			if time.Since(last) >= redrawEvery {
				update()
			}
		case text.Len() == 0 && !ans.Thinking:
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

// lines renders answer, the model's hostile text, for the panel.
func (a *assistant) lines(answer, path string) func(cols int) []string {
	return func(cols int) []string {
		r := ai.RenderAnswer(answer, a.answerOptions(path, cols))
		return strings.Split(strings.Trim(r.Text, "\n"), "\n")
	}
}
