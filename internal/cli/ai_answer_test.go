//go:build kmdai

package cli

import (
	"bufio"
	"path/filepath"
	"strings"
	"testing"
)

// answerRun runs kmd with args, the AI on and pointed at url, and the
// document on standard input when stdin is not "".
func answerRun(t *testing.T, url, stdin string, args ...string) result {
	t.Helper()
	cfg := writeConfig(t, "ai = on\nai-url = "+url+"\n")
	return run(t, func(e *Env) {
		e.Getenv = envMap(map[string]string{"KMD_CONFIG": cfg, "HOME": t.TempDir()})
		e.StdinTTY = stdin == ""
		e.Stdin = strings.NewReader(stdin)
	}, args...)
}

func TestAISummaryFromStdin(t *testing.T) {
	srv := newFakeServer(t, func(w *bufio.Writer) {
		event(w, `{"reasoning_content":"hmm"}`)
		event(w, `{"content":"It is **about** cats"}`)
		event(w, `{"content":" \u001b[31mand dogs."}`)
		_, _ = w.WriteString("data: [DONE]\n\n")
	})
	r := answerRun(t, srv.url, "# Pets\n\nCats and dogs.\n", "--summary", "-c", "never")
	if r.code != 0 || r.errOut != "" {
		t.Fatalf("code %d, stderr %q", r.code, r.errOut)
	}
	if prompt := srv.nextPrompt(t); !strings.Contains(prompt, "<document>\n# Pets\n\nCats and dogs.\n\n</document>") ||
		!strings.HasSuffix(prompt, "a bullet list.") {
		t.Errorf("prompt:\n%s", prompt)
	}
	// rendered as Markdown, plain with -c never, the ESC removed, the
	// reasoning left out
	if !strings.Contains(r.out, "It is about cats [31mand dogs.") || strings.ContainsAny(r.out, "\x1b*") || strings.Contains(r.out, "hmm") {
		t.Errorf("output %q", r.out)
	}
}

func TestAIAsk(t *testing.T) {
	srv := newFakeServer(t, func(w *bufio.Writer) {
		event(w, `{"content":"Two: see [the list](list.md)."}`)
		_, _ = w.WriteString("data: [DONE]\n\n")
	})
	doc := writeFile(t, "doc.md", "# Pets\n\nCats and dogs.\n")
	r := answerRun(t, srv.url, "", "--ask", "How many pets?", doc, "-c", "always", "--hyperlinks", "always")
	if r.code != 0 || r.errOut != "" {
		t.Fatalf("code %d, stderr %q", r.code, r.errOut)
	}
	if prompt := srv.nextPrompt(t); !strings.HasSuffix(prompt, "about the document above: How many pets?") {
		t.Errorf("prompt:\n%s", prompt)
	}
	// colored, and links resolve against the document's folder
	list := "file://" + filepath.Join(filepath.Dir(doc), "list.md")
	if !strings.Contains(r.out, "\x1b[") || !strings.Contains(r.out, "\x1b]8;;"+list) {
		t.Errorf("output %q", r.out)
	}
}

// --section sends only that section's source, from a file or stdin.
func TestAISummaryOfASection(t *testing.T) {
	srv := newFakeServer(t, func(w *bufio.Writer) {
		event(w, `{"content":"Run make."}`)
		_, _ = w.WriteString("data: [DONE]\n\n")
	})
	src := "---\ntitle: x\n---\n# Doc\n\nintro\n\nSet up\n------\n\nrun make\n\n### Linux\n\napt\n\n## Use\n\nkmd file\n"
	doc := writeFile(t, "doc.md", src)
	setUp := "<document>\nSet up\n------\n\nrun make\n\n### Linux\n\napt\n\n\n</document>"
	for _, tc := range []struct {
		stdin string
		args  []string
		want  string
	}{
		{"", []string{"--summary", "-s", "set up", doc}, setUp},
		{src, []string{"--ask", "How?", "--section", "#set-up"}, setUp},
		{"", []string{"--summary", "-s", "inux", doc}, "<document>\n### Linux\n\napt\n\n\n</document>"}, // by its text
		// where the parser found the heading, not a heading-like line before it
		{"<div>\n# Real\n</div>\n\n# Real\n\nbody\n", []string{"--summary", "-s", "real"}, "<document>\n# Real\n\nbody\n\n</document>"},
	} {
		r := answerRun(t, srv.url, tc.stdin, tc.args...)
		if r.code != 0 || r.errOut != "" || !strings.Contains(r.out, "Run make.") {
			t.Errorf("%q: code %d, stdout %q, stderr %q", tc.args, r.code, r.out, r.errOut)
		}
		if prompt := srv.nextPrompt(t); !strings.Contains(prompt, tc.want) {
			t.Errorf("%q: prompt:\n%s", tc.args, prompt)
		}
	}
}

// A long document is cut as in the viewer, and the user is told.
func TestAISummaryOfALongDocument(t *testing.T) {
	srv := newFakeServer(t, func(w *bufio.Writer) {
		event(w, `{"content":"Long."}`)
		_, _ = w.WriteString("data: [DONE]\n\n")
	})
	r := answerRun(t, srv.url, strings.Repeat("filler line\n", 4000), "--summary")
	if r.code != 0 || r.errOut != "kmd: stdin is longer than a request carries: the answer is about its first 32 KiB\n" {
		t.Errorf("code %d, stderr %q", r.code, r.errOut)
	}
	if prompt := srv.nextPrompt(t); !strings.Contains(prompt, "it was cut short") {
		t.Errorf("prompt of %d bytes does not say it was cut", len(prompt))
	}
	r = answerRun(t, srv.url, "# Long one\n\n"+strings.Repeat("filler line\n", 4000), "--summary", "-s", "long")
	if r.errOut != "kmd: the section \"Long one\" of stdin is longer than a request carries: the answer is about its first 32 KiB\n" {
		t.Errorf("stderr %q", r.errOut)
	}
	_ = srv.nextPrompt(t)
}

// What arrived is printed, and the exit status says the answer is not
// complete.
func TestAIAnswerCutShort(t *testing.T) {
	srv := newFakeServer(t, func(w *bufio.Writer) {
		event(w, `{"content":"Half an"}`)
		_, _ = w.WriteString(`data: {"choices":[{"delta":{},"finish_reason":"length"}]}` + "\n\ndata: [DONE]\n\n")
	})
	r := answerRun(t, srv.url, "# Doc\n", "--summary", "-c", "never")
	if r.code != 1 || strings.TrimSpace(r.out) != "Half an" || !strings.Contains(r.errOut, "length limit of 3072 tokens (ai-max-tokens)") {
		t.Errorf("code %d, stdout %q, stderr %q", r.code, r.out, r.errOut)
	}
}

func TestAIAnswerErrors(t *testing.T) {
	empty := newFakeServer(t, func(w *bufio.Writer) { _, _ = w.WriteString("data: [DONE]\n\n") })
	none := "unix://" + filepath.Join(t.TempDir(), "none.sock")
	doc := writeFile(t, "doc.md", "# Doc\n")
	folder := filepath.Dir(writeFile(t, "notes/a.md", "# A\n"))
	for _, tc := range []struct {
		url   string
		stdin string
		args  []string
		code  int
		want  string
	}{
		{none, "", []string{"--summary", doc}, 1, "kmd: cannot reach the local AI server at "},
		{empty.url, "", []string{"--summary", doc}, 1, "kmd: the local AI wrote no answer\n"},
		{none, "", []string{"--summary"}, 2, "need a file, or a document on standard input"},
		{none, "", []string{"--summary", doc, doc}, 2, "are about one document"},
		{none, "", []string{"--ask", " ", doc}, 2, "--ask needs a question"},
		{none, "", []string{"--ask", strings.Repeat("why", 400), doc}, 2, "longer than 1024 bytes"},
		{none, "", []string{"--summary", "--ask", "why?", doc}, 2, "used one at a time"},
		{none, "", []string{"--summary", "--ai-check"}, 2, "used one at a time"},
		{none, "", []string{"--summary", "--toc", doc}, 2, "cannot be combined with"},
		{none, "", []string{"--summary", "--html", doc}, 2, "cannot be combined with"},
		{none, "", []string{"--summary", "-f", doc}, 2, "cannot be combined with"},
		{none, "", []string{"--summary", "--view", doc}, 2, "cannot be combined with"},
		{"http://example.com", "", []string{"--summary", doc}, 2, `kmd: ai-url "http://example.com"`},
		{none, "", []string{"--summary", filepath.Join(t.TempDir(), "missing.md")}, 1, "no such file"},
		{none, "", []string{"--summary", folder}, 1, "is a folder without a README"},
		{none, "", []string{"--summary", "-s", "nope", doc}, 1, `doc.md: no section matching "nope"`},
	} {
		r := answerRun(t, tc.url, tc.stdin, tc.args...)
		if r.code != tc.code || r.out != "" || !strings.Contains(r.errOut, tc.want) {
			t.Errorf("%q: code %d, stdout %q, stderr %q; want %d and %q", tc.args, r.code, r.out, r.errOut, tc.code, tc.want)
		}
	}
}

// With ai = off, nothing is sent: the message says how to turn it on.
func TestAIAnswerOff(t *testing.T) {
	doc := writeFile(t, "doc.md", "# Doc\n")
	cfg := writeConfig(t, "")
	r := run(t, func(e *Env) { e.Getenv = envMap(map[string]string{"KMD_CONFIG": cfg}) }, "--summary", doc)
	if r.code != 2 || r.out != "" || !strings.Contains(r.errOut, "the AI is off: set ai = on") {
		t.Errorf("code %d, stdout %q, stderr %q", r.code, r.out, r.errOut)
	}
}
