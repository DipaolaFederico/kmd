package view

import "bytes"

// headingScanner finds the headings of Markdown source line by line, close
// to how the renderer sees them: ATX and setext headings outside front
// matter and fenced code, in the order of Page.Headings. It does not parse
// HTML blocks, lists or quotes, so a heading-like line inside an HTML block
// counts and a heading inside a list item may not: the text search and the
// summary of a section accept that.
type headingScanner struct {
	skip  int    // lines of front matter still to skip
	fence byte   // the fence of the code block the scan is in (0: none)
	prev  []byte // the previous line, trimmed, if it can be a setext heading
}

// newHeadingScanner returns a scanner for data, which it reads only to find
// front matter, skipped as the parser does.
func newHeadingScanner(data []byte) headingScanner {
	return headingScanner{skip: frontMatterLines(data)}
}

// srcHeading is a heading found by headingScanner.
type srcHeading struct {
	text   []byte // raw, as in the source
	level  int    // 1–6
	setext bool   // underlined: the text is on the line before
}

// next reads the next line and reports whether it makes a heading: the
// line itself (ATX) or the one before it, which it underlines (setext).
func (s *headingScanner) next(line []byte) (h srcHeading, ok bool) {
	if s.skip > 0 {
		s.skip--
		return h, false
	}
	t := bytes.TrimLeft(line, " ")
	switch {
	case len(line)-len(t) > 3: // indented code: nothing to track
	case s.fence != 0:
		if bytes.HasPrefix(t, []byte{s.fence, s.fence, s.fence}) {
			s.fence = 0
		}
	case bytes.HasPrefix(t, []byte("```")) || bytes.HasPrefix(t, []byte("~~~")):
		s.fence = t[0]
	case len(t) > 0 && t[0] == '#':
		h.text, h.level, ok = atxHeading(t)
	case len(s.prev) > 0:
		if h.level = setextLevel(t); h.level > 0 {
			h.text, h.setext, ok = s.prev, true, true
		}
	}
	s.prev = bytes.TrimSpace(line)
	if s.fence != 0 || ok {
		s.prev = nil // a heading is no setext text: "# A" then "---" is a rule
	}
	return h, ok
}

// frontMatterLines is the number of lines of the YAML front matter at the
// start of data, as md.Parse finds it: between a first "---" line and a
// "---" or "..." line, with at least one ':' in between; 0 without one.
func frontMatterLines(data []byte) int {
	rest, ok := bytes.CutPrefix(data, []byte("---\n"))
	if !ok {
		if rest, ok = bytes.CutPrefix(data, []byte("---\r\n")); !ok {
			return 0
		}
	}
	colon := false
	for n := 2; len(rest) > 0; n++ {
		line, after, _ := bytes.Cut(rest, []byte("\n"))
		switch line = bytes.TrimRight(line, " \t\r"); {
		case string(line) == "---" || string(line) == "...":
			if !colon {
				return 0
			}
			return n
		case bytes.IndexByte(line, ':') >= 0:
			colon = true
		}
		rest = after
	}
	return 0
}

// setextLevel is the level of the heading that t (indented at most 3
// spaces) underlines: 1 for "===", 2 for "---", 0 when it is no underline.
func setextLevel(t []byte) int {
	switch t = bytes.TrimSpace(t); {
	case allSame(t, '=', 1):
		return 1
	case allSame(t, '-', 2):
		return 2
	}
	return 0
}

// allSame reports whether b is at least n bytes, all c (a setext underline).
func allSame(b []byte, c byte, n int) bool {
	if len(b) < n {
		return false
	}
	for _, x := range b {
		if x != c {
			return false
		}
	}
	return true
}

// atxHeading returns the text and level of an ATX heading line
// ("## Title ##").
func atxHeading(t []byte) (text []byte, level int, ok bool) {
	n := 0
	for n < len(t) && t[n] == '#' {
		n++
	}
	if n > 6 || n < len(t) && t[n] != ' ' && t[n] != '\t' {
		return nil, 0, false
	}
	s := bytes.TrimSpace(t[n:])
	if c := bytes.TrimRight(s, "#"); len(c) == 0 || bytes.HasSuffix(c, []byte(" ")) {
		s = bytes.TrimSpace(c)
	}
	return s, n, true
}
