//go:build kmdai

package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/DipaolaFederico/kmd/internal/ai"
	"github.com/DipaolaFederico/kmd/internal/render"
)

// errAnswerModes: --summary and --ask print an answer about a whole
// document, so the flags that choose another output make no sense with them.
var errAnswerModes = errors.New("--summary and --ask print an answer: they cannot be combined with --html, --toc, --section, --follow, --slides or --notes")

// answer prints the summary of a document (--summary), or the answer to a
// question about it (--ask), rendered as Markdown, for scripts: the
// document is a file or standard input, sent whole when it fits in a
// request and cut short otherwise, as in the viewer. The exit status is 0
// for a complete answer, 1 when the server fails or the answer is cut
// short (what arrived is printed), 2 for a mistake in the command line or
// the configuration.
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
	files := []string{name}
	resolveDirs(files) // a folder with a README stands for it
	name = files[0]
	src, folder, err := newSources(name).read(name, env.Stdin)
	if err != nil {
		printErr(env.Stderr, err)
		return 1
	}
	req, truncated := ai.Summary(src)
	if o.ai.asking {
		req, truncated = ai.Question(src, o.ai.ask)
	}
	if truncated {
		fmt.Fprintf(env.Stderr, "kmd: %s is longer than a request carries: the answer is about its first %d KiB\n",
			render.Clean(displayName(name)), ai.MaxInput>>10)
	}
	var text strings.Builder
	err = c.Chat(context.Background(), req, func(d ai.Delta) error {
		if text.Len() < ai.MaxAnswer { // the rest would not be rendered
			text.WriteString(d.Content)
		}
		return nil
	})
	if text.Len() > 0 {
		opts := s.docOptions(name, docBase(name, folder)) // links resolve as the document's
		if _, werr := io.WriteString(env.Stdout, ai.RenderAnswer(text.String(), opts).Text); werr != nil {
			return 1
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

// answerInput checks the command line of --summary and --ask and returns
// the document they are about: one file or folder, or standard input.
func answerInput(env Env, o options) (string, error) {
	for _, f := range []string{"html", "unsafe-html", "toc", "s", "section", "f", "follow", "slides", "notes"} {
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
