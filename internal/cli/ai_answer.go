//go:build kmdai

package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/DipaolaFederico/kmd/internal/ai"
	"github.com/DipaolaFederico/kmd/internal/md"
	"github.com/DipaolaFederico/kmd/internal/render"
)

// errAnswerModes: --summary and --ask print an answer about a document, so
// the flags that choose another output make no sense with them.
var errAnswerModes = errors.New("--summary and --ask print an answer: they cannot be combined with --html, --toc, --follow, --slides, --notes or --view")

// answer prints the summary of a document (--summary), or the answer to a
// question about it (--ask), rendered as Markdown, for scripts: the
// document is a file or standard input, or only its --section, sent whole
// when it fits in a request and cut short otherwise, as in the viewer. It
// returns the exit status that docs/experimental/ai.md ("From the command
// line") lists.
func answer(env Env, o options, s settings) int {
	name, err := answerInput(env, o)
	if err != nil {
		usageErr(env.Stderr, err)
		return 2
	}
	if !s.ai.on {
		printErr(env.Stderr, errAIOff)
		return 2
	}
	c, err := ai.New(s.ai.Config)
	if err != nil {
		printErr(env.Stderr, err)
		return 2
	}
	name, src, about, err := answerSource(env, s, name, o.section)
	if err != nil {
		printErr(env.Stderr, err)
		return 1
	}
	var req ai.Request
	var truncated bool
	if o.ai.asking {
		req, truncated = ai.Question(src, o.ai.ask)
	} else {
		req, truncated = ai.Summary(src)
	}
	if truncated {
		fmt.Fprintf(env.Stderr, "kmd: %s is longer than a request carries: the answer is about its first %d KiB\n",
			render.Clean(about), ai.MaxInput>>10)
	}
	// Ctrl-C ends kmd, and with it the connection: the server stops too
	var text answerText
	err = c.Chat(context.Background(), req, func(d ai.Delta) error {
		text.add(d.Content)
		return nil
	})
	if text.Len() > 0 {
		opts := s.docOptions(name, docBase(name, false)) // links resolve as the document's (answerSource refuses folders)
		if _, werr := io.WriteString(env.Stdout, ai.RenderAnswer(text.String(), opts).Text); werr != nil && err == nil {
			err = werr // a closed pipe: say so, unless the answer failed first
		}
	} else if err == nil {
		err = errors.New("the local AI wrote no answer")
	}
	if err != nil {
		printErr(env.Stderr, err)
		return 1
	}
	return 0
}

// answerSource reads the document name, or a folder's README, and returns
// the file read, its source or, when sec is not "", that of its section
// under the heading named sec, and what the answer is about, for messages.
func answerSource(env Env, s settings, name, sec string) (file, src, about string, err error) {
	files := []string{name}
	resolveDirs(files) // a folder with a README stands for it
	file = files[0]
	src, folder, err := newSources(file).read(file, env.Stdin)
	if err != nil {
		return "", "", "", err
	}
	if folder {
		// a list of the folder's files, which kmd wrote: not worth asking about
		return "", "", "", fmt.Errorf("%s is a folder without a README", file)
	}
	about = displayName(file)
	if sec == "" {
		return file, src, about, nil
	}
	h := sectionHeading(md.Parse(src, s.mdOpt), sec)
	if h == nil {
		return "", "", "", fmt.Errorf("%s: no section matching %q", about, sec)
	}
	return file, md.SectionSource(src, h), fmt.Sprintf("the section %q of %s", md.PlainText(h), about), nil
}

// answerInput checks the command line of --summary and --ask and returns
// the document they are about: one file or folder, or standard input.
func answerInput(env Env, o options) (string, error) {
	for _, f := range []string{"html", "unsafe-html", "toc", "f", "follow", "slides", "notes", "view"} {
		if o.explicitFlag[f] {
			return "", errAnswerModes
		}
	}
	switch {
	case o.ai.asking && strings.TrimSpace(o.ai.ask) == "":
		return "", errors.New("--ask needs a question: kmd --ask \"QUESTION\" FILE")
	case len(o.ai.ask) > ai.MaxQuestion:
		return "", fmt.Errorf("the question of --ask is longer than %d bytes", ai.MaxQuestion)
	case len(o.files) > 1:
		return "", errors.New("--summary and --ask are about one document")
	case len(o.files) == 1:
		return o.files[0], nil
	case env.StdinTTY:
		return "", errors.New("--summary and --ask need a file, or a document on standard input")
	}
	return "-", nil
}
