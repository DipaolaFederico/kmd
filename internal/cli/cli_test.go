package cli

import (
	"bytes"
	"errors"
	"fmt"
	"github.com/DipaolaFederico/kmd/internal/testlimit"
	"os"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DipaolaFederico/kmd/internal/md"
	"github.com/DipaolaFederico/kmd/internal/view"
)

type result struct {
	code        int
	out, errOut string
	paged       string
}

// safeBuffer is a bytes.Buffer usable from the follow goroutine in tests.
type safeBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *safeBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *safeBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func envMap(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func run(t *testing.T, mod func(*Env), args ...string) result {
	t.Helper()
	var out, errOut bytes.Buffer
	var res result
	home := t.TempDir()
	env := Env{
		Args:   args,
		Stdin:  strings.NewReader("# from stdin"),
		Stdout: &out,
		Stderr: &errOut,
		Getenv: envMap(map[string]string{"HOME": home, "XDG_RUNTIME_DIR": t.TempDir()}),
		Pager: func(c, _ string) error {
			res.paged = c
			return nil
		},
		// never open the real terminal from tests
		View: func(view.Options) error { return errors.New("no viewer in tests") },
	}
	if mod != nil {
		mod(&env)
	}
	res.code = Run(env)
	res.out, res.errOut = out.String(), errOut.String()
	return res
}

func writeFile(t *testing.T, name, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestRenderFile(t *testing.T) {
	p := writeFile(t, "a.md", "# Hello\n\n**world** $x^2$")
	r := run(t, nil, p)
	if r.code != 0 || !strings.Contains(r.out, "HELLO") || strings.Contains(r.out, "\x1b") || !strings.Contains(r.out, "x²") {
		t.Fatalf("code=%d out=%q err=%q", r.code, r.out, r.errOut)
	}
	r = run(t, nil, p, "--color", "always", "-w", "40", "-t", "dracula", "--no-math")
	if r.code != 0 || !strings.Contains(r.out, "\x1b[") || !strings.Contains(r.out, "$x^2$") {
		t.Fatalf("flags ignored: %q", r.out)
	}
	if strings.Contains(r.out, "\x1b]8;;") {
		t.Error("hyperlinks emitted to a non-terminal")
	}
	r = run(t, nil, p, "--hyperlinks", "always", "-c", "always")
	if !strings.Contains(r.out, "Hello") {
		t.Error("hyperlinks always")
	}
	r = run(t, nil, "--commonmark", writeFile(t, "c.md", "~~x~~ www.x.com :rocket: [[Page]]"))
	if !strings.Contains(r.out, "~~x~~") || !strings.Contains(r.out, ":rocket: [[Page]]") {
		t.Errorf("--commonmark kept extensions: %q", r.out)
	}
	w := writeFile(t, "w.md", ":tada: [[My Page#Intro|intro]]")
	if r := run(t, nil, "--html", w); !strings.Contains(r.out, `<p>🎉 <a href="My%20Page.md#Intro">intro</a></p>`) {
		t.Errorf("--html wiki link and emoji: %q", r.out)
	}
}

func TestStdinHelpVersion(t *testing.T) {
	if r := run(t, nil); r.code != 0 || !strings.Contains(r.out, "FROM STDIN") {
		t.Fatalf("stdin: %+v", r)
	}
	if r := run(t, nil, "-"); !strings.Contains(r.out, "FROM STDIN") {
		t.Fatalf("dash: %+v", r)
	}
	if r := run(t, func(e *Env) { e.StdinTTY = true }); r.code != 2 || !strings.Contains(r.errOut, "Usage:") {
		t.Fatalf("no input: %+v", r)
	}
	if r := run(t, nil, "--help"); r.code != 0 || !strings.Contains(r.errOut, "--theme-template") {
		t.Fatalf("help: %+v", r)
	}
	Version = "1.2.3"
	if r := run(t, nil, "-v"); r.code != 0 || r.out != "kmd 1.2.3\n" {
		t.Fatalf("version: %+v", r)
	}
}

func TestErrors(t *testing.T) {
	for _, args := range [][]string{
		{"--color", "sometimes"}, {"--hyperlinks", "x"}, {"--theme", "pink"}, {"-w", "-3"},
		{"--bogus"}, {"--images", "fax"}, {"--theme-template", "nope"}, {"--completion", "tcsh"},
		{"-f"}, {"-f", "a", "b"}, {"-w", "100000"},
	} {
		if r := run(t, nil, args...); r.code != 2 || !strings.Contains(r.errOut, "kmd") {
			t.Errorf("%v: code=%d err=%q", args, r.code, r.errOut)
		}
	}
	p := writeFile(t, "ok.md", "ok")
	r := run(t, nil, "/does/not/exist.md", p)
	if r.code != 1 || !strings.Contains(r.errOut, "exist.md") || !strings.Contains(r.out, "ok") {
		t.Errorf("missing file: %+v", r)
	}
	if r := run(t, nil, t.TempDir()); r.code != 0 || r.errOut != "" {
		t.Errorf("directory: %+v", r)
	}
	if r := run(t, func(e *Env) { e.Stdin = errReader{} }); r.code != 1 {
		t.Errorf("read error: %+v", r)
	}
	if r := run(t, func(e *Env) { e.Stdout = errWriter{} }, p); r.code != 1 {
		t.Errorf("write error: %+v", r)
	}
	// stdin is read once: a reload gets the first result, the error too,
	// never the rest of an oversized document
	s, big := newSources(), strings.NewReader(strings.Repeat("a", maxInput+2))
	for i := range 2 {
		if src, _, err := s.read("-", big); err == nil {
			t.Errorf("read %d: oversized input accepted (%d bytes)", i, len(src))
		}
	}
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, errors.New("boom") }

type errWriter struct{}

func (errWriter) Write([]byte) (int, error) { return 0, errors.New("boom") }

func TestMultipleFilesAndModes(t *testing.T) {
	a := writeFile(t, "a_b.md", "# Alpha\n\n## Sub")
	b := writeFile(t, "-weird.md", "beta")
	r := run(t, nil, a, "--", b)
	for _, s := range []string{"A_B.MD", "-WEIRD.MD", "ALPHA", "beta"} {
		if !strings.Contains(r.out, s) {
			t.Errorf("missing %q in %q", s, r.out)
		}
	}
	r = run(t, nil, "--toc", a)
	if !strings.Contains(r.out, "1  Alpha") || !strings.Contains(r.out, "1.1  Sub") {
		t.Errorf("toc: %q", r.out)
	}
	r = run(t, nil, "--html", a, b)
	for _, s := range []string{"<!DOCTYPE html>", "<title>Alpha</title>", "<h1>Alpha</h1>", "<p>beta</p>", "--bg: #"} {
		if !strings.Contains(r.out, s) {
			t.Errorf("html missing %q", s)
		}
	}
	if r := run(t, nil, "--html"); !strings.Contains(r.out, "<title>from stdin</title>") {
		t.Errorf("html stdin title: %q", r.out[:200])
	}
	if r := run(t, func(e *Env) { e.Stdin = strings.NewReader("text") }, "--html"); !strings.Contains(r.out, "<title>kmd</title>") {
		t.Error("html default title")
	}
	if r := run(t, nil, "-", "-"); strings.Count(r.out, "FROM STDIN") != 2 {
		t.Errorf("stdin twice: %q", r.out)
	}
	evil := writeFile(t, "x.md", "[a](javascript:alert(1)) <script>x</script>")
	if r := run(t, nil, "--html", evil); strings.Contains(r.out, "javascript:") || strings.Contains(r.out, "<script>") ||
		!strings.Contains(r.out, "Content-Security-Policy") {
		t.Errorf("unsafe content in --html: %q", r.out)
	}
	if r := run(t, nil, "--html", "--unsafe-html", evil); !strings.Contains(r.out, "javascript:alert") {
		t.Error("--unsafe-html ignored")
	}
	// control characters in file names never reach the terminal
	bad := filepath.Join(t.TempDir(), "x\x1b]0;PWNED\x07.md")
	if r := run(t, nil, bad); strings.ContainsAny(r.errOut, "\x1b\x07") || r.code != 1 {
		t.Errorf("unsanitized stderr: %q", r.errOut)
	}
	if fileTitle("-") != "stdin" {
		t.Error("stdin title")
	}
}

// TestErrorsAreSanitized: every error kmd prints quotes its arguments
// through Clean, including the errors of Go's flag and os packages, which
// quote them raw (a file named -<ESC>]0;FLAG<BEL>.md expanded by `kmd *`).
func TestErrorsAreSanitized(t *testing.T) {
	home := t.TempDir()
	cfg := filepath.Join(home, "config")
	if err := os.WriteFile(cfg, []byte("bogus\x1b]0;CFG\a = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := map[string]struct {
		env  map[string]string
		args []string
	}{
		"undefined flag":    {nil, []string{"-\x1b]0;FLAG\a.md"}},
		"bad flag value":    {nil, []string{"-w", "x\x1b[2J"}},
		"missing theme":     {nil, []string{"-t=x\x1b]0;T\a.theme", "-"}},
		"theme template":    {nil, []string{"--theme-template", "x\x1b]0;T\a"}},
		"config file":       {map[string]string{"KMD_CONFIG": cfg}, []string{"-"}},
		"missing --follow":  {nil, []string{"-f", "nope\x1b]0;F\a.md"}},
		"missing document":  {nil, []string{"nope\x1b]0;D\a.md"}},
		"bad --base":        {nil, []string{"--base", "http://u\x1b]0;B\a@h/", "-"}},
		"bidi in file name": {nil, []string{"nope\u202e.md"}},
	}
	for name, tc := range cases {
		r := run(t, func(e *Env) {
			m := map[string]string{"HOME": home}
			for k, v := range tc.env {
				m[k] = v
			}
			e.Getenv = envMap(m)
		}, tc.args...)
		if r.code == 0 || r.errOut == "" || strings.ContainsAny(r.errOut, "\x1b\a\u202e") {
			t.Errorf("%s: code %d, stderr %q", name, r.code, r.errOut)
		}
	}
}

// TestFileTitlesAreLiteral: with several files each gets a heading made of
// its name, which must stay text: no link to www.evil.example.md, no block
// injected by a newline.
func TestFileTitlesAreLiteral(t *testing.T) {
	dir := t.TempDir()
	names := []string{"www.evil.example.md", "a@evil.example.md", "a\n\n[x](http:__evil).md", "<b>.md"}
	var paths []string
	for _, n := range names {
		p := filepath.Join(dir, n)
		if err := os.WriteFile(p, []byte("body\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, p)
	}
	r := run(t, nil, append([]string{"-c", "always", "--hyperlinks", "always", "-P"}, paths...)...)
	if r.code != 0 || strings.Contains(r.out, "\x1b]8;;") {
		t.Errorf("a file name became a link: %q", r.out)
	}
	plain := stripTest(r.out)
	for _, want := range []string{"www.evil.example.md", "a@evil.example.md", "a[x](http:__evil).md", "<b>.md"} {
		if !strings.Contains(plain, want) {
			t.Errorf("title %q not shown literally:\n%s", want, plain)
		}
	}
}

func TestTerminalBehaviour(t *testing.T) {
	long := strings.Repeat("line\n\n", 50)
	tty := func(e *Env) {
		e.StdoutTTY, e.Cols, e.Rows = true, 200, 20
		e.Stdin = strings.NewReader(long + "[l](https://x.y)")
	}
	r := run(t, tty)
	if r.paged == "" || r.out != "" {
		t.Fatalf("long output was not paged: out=%d paged=%d", len(r.out), len(r.paged))
	}
	if !strings.Contains(r.paged, "\x1b]8;;https://x.y") {
		t.Error("hyperlinks missing on a terminal")
	}
	if r := run(t, tty, "-P"); r.paged != "" || r.out == "" {
		t.Fatal("--no-pager ignored")
	}
	r = run(t, func(e *Env) {
		tty(e)
		e.Pager = func(string, string) error { return errors.New("no pager") }
	})
	if r.out == "" {
		t.Fatal("no fallback when pager fails")
	}
	for _, kv := range [][2]string{{"NO_COLOR", "1"}, {"TERM", "dumb"}} {
		r = run(t, func(e *Env) {
			e.StdoutTTY, e.Cols = true, 80
			e.Getenv = envMap(map[string]string{kv[0]: kv[1]})
		})
		if strings.Contains(r.out, "\x1b") {
			t.Errorf("%s ignored", kv[0])
		}
	}
	r = run(t, func(e *Env) {
		e.StdoutTTY, e.Cols = true, 400
		e.Stdin = strings.NewReader("---")
	}, "-c", "never")
	if n := strings.Count(r.out, "─"); n != defaultMaxWidth-4 {
		t.Errorf("rule width %d", n)
	}
	// graphics images are never paged
	dir := t.TempDir()
	r = run(t, func(e *Env) {
		tty(e)
		e.Getenv = envMap(map[string]string{"TERM": "xterm-kitty", "COLORTERM": "truecolor"})
		e.Stdin = strings.NewReader(long)
	}, "--images", "auto", filepath.Join(dir, "missing.md"))
	if r.code != 1 {
		t.Errorf("missing file with images: %+v", r)
	}
}

// setting is a line of kmd --config, without its indent.
func setting(key, value string) string { return fmt.Sprintf("%-*s %s", configKeyWidth, key, value) }

func TestConfigFile(t *testing.T) {
	home := t.TempDir()
	cfgDir := filepath.Join(home, ".config", "kmd")
	if err := os.MkdirAll(filepath.Join(cfgDir, "themes"), 0o750); err != nil {
		t.Fatal(err)
	}
	cfg := "# settings\ntheme = nord\nwidth = 50\nmax-width = 90\ncolor = always\nmath = off\ndiagrams = no\nimages = none\nimage-rows = 5\nhyperlinks = never\npager = \"\"\n"
	if err := os.WriteFile(filepath.Join(cfgDir, "config"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "themes", "mine.theme"), []byte("inherit = nord\nred = #ff0000\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	withHome := func(extra map[string]string) func(*Env) {
		return func(e *Env) {
			m := map[string]string{"HOME": home}
			for k, v := range extra {
				m[k] = v
			}
			e.Getenv = envMap(m)
			e.Stdin = strings.NewReader("$x$\n\n---")
		}
	}
	r := run(t, withHome(nil))
	if !strings.Contains(r.out, "\x1b[") || !strings.Contains(r.out, "$x$") || strings.Count(r.out, "─") != 46 {
		t.Errorf("config not applied: %q", r.out)
	}
	r = run(t, withHome(nil), "--config")
	for _, s := range []string{setting("theme", "nord"), setting("math", "off"), setting("pager", "(disabled)"), "# dark-theme"} {
		if !strings.Contains(r.out, s) {
			t.Errorf("--config missing %q:\n%s", s, r.out)
		}
	}
	r = run(t, withHome(nil), "--list-themes", "-c", "never")
	if !strings.Contains(r.out, "catppuccin-mocha\n") || !strings.Contains(r.out, "mine\n") {
		t.Errorf("list-themes plain: %q", r.out)
	}
	r = run(t, withHome(nil), "--list-themes")
	if !strings.Contains(r.out, "▸ nord") || !strings.Contains(r.out, "Your themes") {
		t.Errorf("list-themes pretty: %q", r.out)
	}
	if r := run(t, withHome(map[string]string{"KMD_THEME": "mine"}), "--config"); !strings.Contains(r.out, setting("theme", "mine")) {
		t.Errorf("KMD_THEME ignored: %s", r.out)
	}
	// auto theme uses COLORFGBG
	if r := run(t, withHome(map[string]string{"KMD_THEME": "auto", "COLORFGBG": "0;15"}), "--config"); !strings.Contains(r.out, "tokyo-night-day") {
		t.Errorf("auto light: %s", r.out)
	}
	// invalid config
	for _, bad := range []string{"nokey", "width = x", "color = sometimes", "math = maybe", "unknown = 1", "images = fax", "ai = maybe", "ai-key-file = ai-key"} {
		if err := os.WriteFile(filepath.Join(cfgDir, "config"), []byte(bad), 0o600); err != nil {
			t.Fatal(err)
		}
		if r := run(t, withHome(nil)); r.code != 2 {
			t.Errorf("bad config %q accepted", bad)
		}
	}
	if _, err := loadConfig(t.TempDir()); err == nil {
		t.Error("directory as config accepted")
	}
}

// A relative XDG_CONFIG_HOME, HOME or KMD_CONFIG (an unexpanded "~/.config"
// in environment.d, say) would load the config, and run its pager, from
// the folder kmd runs in: it is ignored, or refused for KMD_CONFIG.
func TestConfigPathRelative(t *testing.T) {
	abs := t.TempDir()
	for _, tc := range []struct {
		env  map[string]string
		want string
	}{
		{map[string]string{"KMD_CONFIG": filepath.Join(abs, "c")}, filepath.Join(abs, "c")},
		{map[string]string{"XDG_CONFIG_HOME": abs}, filepath.Join(abs, "kmd", "config")},
		{map[string]string{"HOME": abs}, filepath.Join(abs, ".config", "kmd", "config")},
		{map[string]string{"XDG_CONFIG_HOME": "~/.config", "HOME": abs}, filepath.Join(abs, ".config", "kmd", "config")},
		{map[string]string{"XDG_CONFIG_HOME": "~/.config", "HOME": "~"}, ""},
		{nil, ""},
	} {
		if got, err := configPath(envMap(tc.env)); err != nil || got != tc.want {
			t.Errorf("configPath(%v) = %q, %v; want %q", tc.env, got, err, tc.want)
		}
	}
	if _, err := configPath(envMap(map[string]string{"KMD_CONFIG": "kmd.conf"})); err == nil {
		t.Error("relative KMD_CONFIG accepted")
	}

	// end to end: a config with a pager in ./~/.config/kmd is not used
	cwd := t.TempDir()
	t.Chdir(cwd)
	if err := os.MkdirAll(filepath.Join(cwd, "~", ".config", "kmd"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cwd, "~", ".config", "kmd", "config"), []byte("theme = nope\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := run(t, func(e *Env) { e.Getenv = envMap(map[string]string{"XDG_CONFIG_HOME": "~/.config"}) }, "--config")
	if r.code != 0 || strings.Contains(r.out, "~/.config") {
		t.Errorf("relative XDG_CONFIG_HOME used: %d %q %q", r.code, r.out, r.errOut)
	}
	r = run(t, func(e *Env) { e.Getenv = envMap(map[string]string{"KMD_CONFIG": "~/.config/kmd/config"}) }, "--config")
	if r.code != 2 || !strings.Contains(r.errOut, "absolute") {
		t.Errorf("relative KMD_CONFIG: %d %q", r.code, r.errOut)
	}
}

func TestCompletionAndTemplate(t *testing.T) {
	for shell, want := range map[string]string{"bash": "complete -o filenames", "zsh": "#compdef kmd", "fish": "complete -c kmd"} {
		if r := run(t, nil, "--completion", shell); r.code != 0 || !strings.Contains(r.out, want) {
			t.Errorf("%s completion: %+v", shell, r)
		}
	}
	if r := run(t, nil, "--theme-template", "nord"); r.code != 0 || !strings.Contains(r.out, "inherit = nord") {
		t.Errorf("template: %+v", r)
	}
}

func TestFollow(t *testing.T) {
	p := writeFile(t, "live.md", "# One")
	stop := make(chan struct{})
	var out safeBuffer
	done := make(chan int)
	go func() {
		done <- Run(Env{Args: []string{"-f", p}, Stdout: &out, Stderr: &out, Getenv: envMap(nil),
			StdoutTTY: true, Interrupt: stop, Poll: 5 * time.Millisecond})
	}()
	waitFor := func(s string) {
		deadline := time.Now().Add(testlimit.Scale() * 3 * time.Second)
		for !strings.Contains(out.String(), s) {
			if time.Now().After(deadline) {
				t.Fatalf("timeout waiting for %q in %q", s, out.String())
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	waitFor("One")
	if err := os.WriteFile(p, []byte("# Two, longer"), 0o600); err != nil {
		t.Fatal(err)
	}
	waitFor("Two")
	// an editor replacing the file must not stop the preview
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	time.Sleep(30 * time.Millisecond)
	if err := os.WriteFile(p, []byte("# Three, after replace"), 0o600); err != nil {
		t.Fatal(err)
	}
	waitFor("Three")
	if !strings.Contains(out.String(), "\x1b[H\x1b[2J") {
		t.Error("screen not cleared")
	}
	close(stop)
	if code := <-done; code != 0 {
		t.Errorf("follow exit = %d", code)
	}
	if r := run(t, nil, "-f", "-"); r.code != 2 {
		t.Error("follow stdin")
	}
	if r := run(t, nil, "-f", filepath.Join(t.TempDir(), "gone.md")); r.code != 1 {
		t.Error("follow missing file")
	}
}

func TestSystemPager(t *testing.T) {
	var out, errOut bytes.Buffer
	if err := systemPager(&out, &errOut)("hello", "cat"); err != nil || out.String() != "hello" {
		t.Fatalf("cat pager: %v %q", err, out.String())
	}
	if err := systemPager(&out, &errOut)("x", "false"); err != nil {
		t.Fatal("a pager exiting non-zero must not trigger a second copy")
	}
	if err := systemPager(&out, &errOut)("x", "definitely-not-a-pager-kmd"); err == nil {
		t.Fatal("missing pager did not fail")
	}
	if err := systemPager(&out, &errOut)("x", ""); err == nil {
		t.Fatal("empty pager did not fail")
	}
}

func TestBuiltinViewer(t *testing.T) {
	dir := t.TempDir()
	long := strings.Repeat("line\n\n", 50)
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	a := write("a.md", "# A\n\n[to b](b.md#end)\n\n"+long+"![img](pic.png)\n")
	b := write("b.md", "# B\n\n"+long+"## End\n\n[back](a.md)\n")

	var got view.Options
	viewer := func(e *Env) {
		e.StdoutTTY, e.Cols, e.Rows = true, 100, 20
		e.Getenv = envMap(map[string]string{"TERM": "xterm-kitty", "COLORTERM": "truecolor", "HOME": t.TempDir()})
		e.View = func(o view.Options) error { got = o; return nil }
	}
	r := run(t, viewer, a)
	if r.out != "" || r.paged != "" || r.code != 0 {
		t.Fatalf("viewer not used: %+v", r)
	}
	if got.Start != a || !got.Mouse || got.Select == "" || got.Bar == "" {
		t.Errorf("options: %+v", got)
	}
	p, err := got.Load(got.Start, 60)
	if err != nil || len(p.Links) != 1 || !strings.HasSuffix(p.Links[0].Href, "/b.md#end") || p.Anchors["a"] == 0 {
		t.Fatalf("load a: %v %+v", err, p)
	}
	if strings.Contains(strings.Join(p.Lines, "\n"), "\x1b_G") {
		t.Error("kitty graphics in the viewer (should be blocks)")
	}
	for _, l := range p.Lines {
		if w := len([]rune(stripTest(l))); w > 60 {
			t.Errorf("line wider than the terminal: %d", w)
		}
	}
	p, err = got.Load(b, 300) // explicit page; wide terminal capped by max-width
	if err != nil || p.Anchors["end"] == 0 {
		t.Fatalf("load b: %v", err)
	}
	if _, err := got.Load(filepath.Join(dir, "missing.md"), 80); err == nil || !strings.Contains(err.Error(), "missing.md") {
		t.Errorf("missing page: %v", err)
	}

	// several files: one page, anchors and links shifted to their file
	r = run(t, viewer, a, b)
	if got.Start != "" {
		t.Errorf("start for several files: %q", got.Start)
	}
	p, _ = got.Load("", 80)
	if len(p.Links) != 2 || p.Links[1].Spans[0].Line <= p.Links[0].Spans[0].Line || p.Anchors["end"] <= p.Anchors["a"] {
		t.Errorf("merged page: %+v %v", p.Links, p.Anchors)
	}
	if !strings.Contains(strings.Join(p.Lines, "\n"), "b.md") {
		t.Error("file titles missing")
	}

	// stdin is read once and kept for re-renders
	r = run(t, func(e *Env) {
		viewer(e)
		e.Stdin = strings.NewReader(long + "[x](x.md)")
	})
	p1, _ := got.Load("", 80)
	p2, _ := got.Load("", 50)
	if r.code != 0 || len(p1.Links) != 1 || len(p2.Links) != 1 || len(p2.Lines) <= len(p1.Lines)-1 {
		t.Errorf("stdin re-render: %d %d", len(p1.Lines), len(p2.Lines))
	}

	// a fixed width is kept (but never wider than the terminal)
	run(t, viewer, "-w", "70", a)
	p, _ = got.Load("", 50)
	for _, l := range p.Lines {
		if w := len([]rune(stripTest(l))); w > 50 {
			t.Errorf("fixed width exceeds terminal: %d", w)
		}
	}

	// mouse = off; KMD_PAGER selects an external pager instead
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".config", "kmd"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".config", "kmd", "config"), []byte("mouse = off\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run(t, func(e *Env) {
		viewer(e)
		e.Getenv = envMap(map[string]string{"HOME": home})
	}, a)
	if got.Mouse {
		t.Error("mouse = off ignored")
	}
	r = run(t, func(e *Env) {
		viewer(e)
		e.Getenv = envMap(map[string]string{"HOME": home, "KMD_PAGER": "less -R"})
		e.View = func(view.Options) error { t.Error("viewer used with KMD_PAGER"); return nil }
	}, a)
	if r.paged == "" {
		t.Error("KMD_PAGER pager not used")
	}
	r = run(t, nil, "--config")
	if !strings.Contains(r.out, setting("pager", "builtin")) || !strings.Contains(r.out, setting("mouse", "on")) {
		t.Errorf("--config: %s", r.out)
	}
	if _, err := loadConfig(writeConfig(t, "mouse = maybe\n")); err == nil {
		t.Error("bad mouse value accepted")
	}
}

func writeConfig(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// stripTest removes SGR and OSC sequences from a painted line.
func stripTest(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		switch {
		case s[i] == 0x1b && i+1 < len(s) && s[i+1] == '[':
			for i < len(s) && (s[i] < 0x40 || s[i] > 0x7e || s[i] == '[') {
				i++
			}
		case s[i] == 0x1b && i+1 < len(s) && s[i+1] == ']':
			i += strings.Index(s[i:], "\x1b\\") + 1
		default:
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

func TestViewAlwaysAndFollow(t *testing.T) {
	dir := t.TempDir()
	short := filepath.Join(dir, "short.md")
	if err := os.WriteFile(short, []byte("# Short\n\n[x](x.md)\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var got *view.Options
	tty := func(home string, extra ...string) func(*Env) {
		return func(e *Env) {
			e.StdoutTTY, e.Cols, e.Rows = true, 100, 40
			env := map[string]string{"HOME": home}
			for i := 0; i+1 < len(extra); i += 2 {
				env[extra[i]] = extra[i+1]
			}
			e.Getenv = envMap(env)
			e.View = func(o view.Options) error { got = &o; return nil }
		}
	}
	home := t.TempDir()

	got = nil
	if r := run(t, tty(home), short); got != nil || r.out == "" {
		t.Error("short document opened the viewer without --view")
	}
	got = nil
	if r := run(t, tty(home), "--view", short); got == nil || r.out != "" || got.Watch {
		t.Error("--view ignored")
	}
	got = nil
	run(t, tty(home, "KMD_PAGER", "less -R"), "--view", short) // explicit flag wins over the pager
	if got == nil {
		t.Error("--view with an external pager")
	}

	cfgHome := t.TempDir()
	if err := os.MkdirAll(filepath.Join(cfgHome, ".config", "kmd"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgHome, ".config", "kmd", "config"), []byte("view = always\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got = nil
	if run(t, tty(cfgHome), short); got == nil {
		t.Error("view = always ignored")
	}
	got = nil
	if run(t, tty(cfgHome), "-P", short); got != nil {
		t.Error("-P must win over view = always")
	}
	if r := run(t, tty(cfgHome), "--config"); !strings.Contains(r.out, setting("view", "always")) {
		t.Errorf("--config view: %s", r.out)
	}
	if _, err := loadConfig(writeConfig(t, "view = sometimes\n")); err == nil {
		t.Error("bad view value accepted")
	}

	// -f on a terminal: the viewer, watching the file
	got = nil
	if r := run(t, tty(home), "-f", short); got == nil || !got.Watch || got.Start != short || r.code != 0 {
		t.Errorf("-f did not use the watching viewer: %+v", got)
	}
	// stdin, --html and -P keep the classic follow
	stop := make(chan struct{})
	close(stop)
	got = nil
	run(t, func(e *Env) { tty(home)(e); e.Interrupt = stop; e.Poll = time.Millisecond }, "-f", "-P", short)
	if got != nil {
		t.Error("-f -P used the viewer")
	}
}

func TestViewerRendersOnce(t *testing.T) {
	dir := t.TempDir()
	png := filepath.Join(dir, "p.png")
	if err := os.WriteFile(png, gradientPNG(t), 0o600); err != nil {
		t.Fatal(err)
	}
	long := filepath.Join(dir, "long.md")
	short := filepath.Join(dir, "short.md")
	_ = os.WriteFile(long, []byte("![p](p.png)\n\n"+strings.Repeat("line\n\n", 60)), 0o600)
	_ = os.WriteFile(short, []byte("![p](p.png)\n\n[x](x.md)\n"), 0o600)
	var got *view.Options
	kitty := func(e *Env) {
		e.StdoutTTY, e.Cols, e.Rows = true, 90, 30
		e.Getenv = envMap(map[string]string{"TERM": "xterm-kitty", "COLORTERM": "truecolor", "HOME": t.TempDir()})
		e.View = func(o view.Options) error { got = &o; return nil }
	}
	run(t, kitty, long)
	if got == nil || got.First == nil || got.FirstCols != 90 || len(got.First.Lines) < 60 {
		t.Fatalf("long document: first page not handed over: %+v", got)
	}
	if strings.Contains(strings.Join(got.First.Lines, ""), "\x1b_G") {
		t.Error("first page has kitty graphics")
	}
	got = nil
	r := run(t, kitty, short) // fits: printed with real terminal graphics
	if got != nil || !strings.Contains(r.out, "\x1b_G") {
		t.Errorf("short document: viewer=%v kitty=%v", got != nil, strings.Contains(r.out, "\x1b_G"))
	}
}

// gradientPNG returns the repository's small test image.
func gradientPNG(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "testdata", "gradient.png"))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestVersionFromBuildInfo(t *testing.T) {
	info := func(v string) func() (*debug.BuildInfo, bool) {
		return func() (*debug.BuildInfo, bool) {
			return &debug.BuildInfo{Main: debug.Module{Version: v}}, true
		}
	}
	none := func() (*debug.BuildInfo, bool) { return nil, false }
	for _, c := range []struct {
		stamped string
		read    func() (*debug.BuildInfo, bool)
		want    string
	}{
		{"v1.2.3", info("v9.9.9"), "v1.2.3"}, // -ldflags wins
		{"dev", info("v0.4.0"), "v0.4.0"},    // go install …@v0.4.0
		{"dev", info("(devel)"), "dev"},      // go build in a checkout
		{"dev", info(""), "dev"},
		{"dev", none, "dev"},
	} {
		if got := versionFrom(c.stamped, c.read); got != c.want {
			t.Errorf("versionFrom(%q) = %q, want %q", c.stamped, got, c.want)
		}
	}
}

func TestSection(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "doc.md")
	src := "# Doc\n\nintro\n\n## 📦 Install\n\nstep one\n\n## Usage\n\nrun it\n"
	if err := os.WriteFile(p, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"install", "#-install", "INST", "📦 Install"} {
		r := run(t, nil, "-c", "never", "-s", q, p)
		if r.code != 0 || !strings.Contains(r.out, "step one") || strings.Contains(r.out, "intro") || strings.Contains(r.out, "run it") {
			t.Errorf("-s %q: %+v", q, r)
		}
	}
	// the anchor wins over a heading that merely contains the text
	if r := run(t, nil, "-c", "never", "--section", "doc", p); !strings.Contains(r.out, "intro") || !strings.Contains(r.out, "run it") {
		t.Errorf("level-1 section: %+v", r)
	}
	if r := run(t, nil, "--toc", "-c", "never", "-s", "usage", p); r.code != 0 || !strings.Contains(r.out, "Usage") || strings.Contains(r.out, "Install") {
		t.Errorf("toc of a section: %+v", r)
	}
	if r := run(t, nil, "--html", "-s", "usage", p); r.code != 0 || !strings.Contains(r.out, "run it") || strings.Contains(r.out, "step one") {
		t.Errorf("html of a section: %+v", r)
	}
	r := run(t, nil, "-s", "nope\x1b[2J", p)
	if r.code != 1 || !strings.Contains(r.errOut, "no section matching") || strings.Contains(r.errOut, "\x1b") {
		t.Errorf("missing section: %+v", r)
	}
	if r := run(t, nil, "-s", "  ", p); r.code != 1 {
		t.Errorf("blank section name: %+v", r)
	}
	// the viewer keeps the section when it re-renders the start document
	var got view.Options
	viewer := func(e *Env) {
		e.StdoutTTY, e.Cols, e.Rows = true, 80, 3
		e.View = func(o view.Options) error { got = o; return nil }
	}
	if r := run(t, viewer, "-s", "install", p); r.code != 0 {
		t.Fatalf("viewer: %+v", r)
	}
	pg, err := got.Load(got.Start, 70)
	if err != nil || strings.Contains(stripTest(strings.Join(pg.Lines, "\n")), "intro") {
		t.Errorf("viewer reload lost the section: %v", err)
	}
	if _, err := got.Load(got.Start+"x", 70); err == nil {
		t.Error("other documents are loaded whole (and missing ones fail)")
	}
}

// Every long option in --help must be offered by every shell completion.
func TestCompletionsCoverFlags(t *testing.T) {
	var flags []string
	for _, f := range strings.Fields(usage) {
		f = strings.TrimRight(f, ",:")
		if strings.HasPrefix(f, "--") && len(f) > 2 && f[2] >= 'a' && f[2] <= 'z' && !strings.ContainsAny(f, "=|") {
			flags = append(flags, f)
		}
	}
	if len(flags) < 20 {
		t.Fatalf("parsed only %d flags from the usage text", len(flags))
	}
	for shell, script := range map[string]string{"bash": bashCompletion, "zsh": zshCompletion, "fish": fishCompletion} {
		for _, f := range flags {
			name := f
			if shell == "fish" {
				name = "-l " + f[2:]
			}
			if !strings.Contains(script, name) {
				t.Errorf("%s completion lacks %s", shell, f)
			}
		}
	}
}

func TestDirectories(t *testing.T) {
	dir := t.TempDir()
	mk := func(name, body string) {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	mk("withreadme/README.md", "# Readme here\n\n[guide](guide.md)\n")
	mk("withreadme/guide.md", "# Guide\n")
	mk("plain/b.md", "# B\n")
	mk("plain/a b.md", "# A\n")
	mk("plain/http:x.md", "# colon\n")
	mk("plain/*star*.md", "# star\n")
	mk("plain/notes.txt", "no")
	mk("plain/.hidden.md", "# hidden\n")
	mk("plain/sub/c.md", "# C\n")
	if err := os.Symlink(filepath.Join(dir, "plain", "sub"), filepath.Join(dir, "plain", "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "missing"), filepath.Join(dir, "plain", "dangling.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "empty"), 0o750); err != nil {
		t.Fatal(err)
	}
	// a README symlinked to a file that is not Markdown is not shown
	mk("secret", "TOKEN=123")
	if err := os.Mkdir(filepath.Join(dir, "trap"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "secret"), filepath.Join(dir, "trap", "README.md")); err != nil {
		t.Fatal(err)
	}
	if r := run(t, nil, "-c", "never", filepath.Join(dir, "trap")); strings.Contains(r.out, "TOKEN") || !strings.Contains(r.out, "README.md") {
		t.Errorf("symlinked README: %+v", r)
	}

	// a folder with a README renders it, with links relative to the folder
	r := run(t, nil, "-c", "never", "--hyperlinks", "always", filepath.Join(dir, "withreadme"))
	if r.code != 0 || !strings.Contains(r.out, "README HERE") || !strings.Contains(r.out, filepath.ToSlash(filepath.Join(dir, "withreadme", "guide.md"))) {
		t.Fatalf("readme: %+v", r)
	}
	// otherwise a listing: folders, then Markdown files, without hidden ones
	r = run(t, nil, "-c", "never", filepath.Join(dir, "plain"))
	out := r.out
	for _, want := range []string{"PLAIN/", "Folders", "link/", "sub/", "Documents", "a b.md (./a%20b.md)", "b.md", "http:x.md (./http:x.md)", "*star*.md"} {
		if !strings.Contains(out, want) {
			t.Errorf("listing lacks %q:\n%s", want, out)
		}
	}
	for _, bad := range []string{"notes.txt", ".hidden", "dangling"} {
		if strings.Contains(out, bad) {
			t.Errorf("listing shows %q", bad)
		}
	}
	if strings.Index(out, "sub/") > strings.Index(out, "Documents") {
		t.Error("folders come first")
	}
	if r := run(t, nil, "-c", "never", filepath.Join(dir, "empty")); r.code != 0 || !strings.Contains(r.out, "No Markdown documents") {
		t.Errorf("empty folder: %+v", r)
	}
	// the viewer follows the listing's links
	var got view.Options
	viewer := func(e *Env) {
		e.StdoutTTY, e.Cols, e.Rows = true, 80, 3
		e.View = func(o view.Options) error { got = o; return nil }
	}
	run(t, viewer, filepath.Join(dir, "plain"))
	p, err := got.Load(got.Start, 80)
	if err != nil {
		t.Fatal(err)
	}
	var hrefs []string
	for _, l := range p.Links {
		hrefs = append(hrefs, l.Href)
	}
	want := "file://" + filepath.ToSlash(filepath.Join(dir, "plain", "a b.md"))
	if !strings.Contains(strings.Join(hrefs, " "), strings.ReplaceAll(want, " ", "%20")) {
		t.Errorf("links %v lack %s", hrefs, want)
	}
}

func TestDirectoryListingBound(t *testing.T) {
	dir := t.TempDir()
	for i := range maxDirEntries + 5 {
		if err := os.WriteFile(filepath.Join(dir, "f"+strconv.Itoa(i)+".md"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	r := run(t, nil, "-c", "never", "-P", dir)
	if !strings.Contains(r.out, "Only the first 2000 entries") || strings.Count(r.out, "(./f") != maxDirEntries {
		t.Errorf("bound: %d entries", strings.Count(r.out, "(./f"))
	}
}

func TestSlidesMode(t *testing.T) {
	p := writeFile(t, "deck.md", "# One\n\n[web](https://x.y) and `code`\n\n```go\nx := 1\n```\n\n---\n\n## Two\n\nsecond\n")
	var got view.Options
	tty := func(e *Env) {
		e.StdoutTTY, e.Cols, e.Rows = true, 100, 30
		e.View = func(o view.Options) error { got = o; return nil }
	}
	r := run(t, tty, "--slides", p)
	if r.code != 0 || got.Slides == nil || got.Start != p {
		t.Fatalf("slides: %+v", r)
	}
	deck, err := got.Slides(100, 30)
	if err != nil || len(deck.Slides) != 2 {
		t.Fatalf("pages: %v %v", deck, err)
	}
	pages := deck.Slides
	first := pages[0]
	// centered: indented to the middle of a 100-column terminal, moved down
	if !strings.HasPrefix(first.Lines[first.Headings[0].Line], strings.Repeat(" ", 5)) || first.Headings[0].Line < 5 {
		t.Errorf("not centered: %q at %d", first.Lines[first.Headings[0].Line], first.Headings[0].Line)
	}
	l := first.Links[0].Spans[0]
	if line := stripTest(first.Lines[l.Line]); !strings.HasPrefix(string([]rune(line)[l.Col:]), "web") {
		t.Errorf("link span not moved with the slide: %q col %d", line, l.Col)
	}
	if c := first.Code[0]; !strings.Contains(stripTest(first.Lines[c.Start]), "╭") {
		t.Errorf("code block not moved: %q", first.Lines[c.Start])
	}
	if s := stripTest(strings.Join(pages[1].Lines, "\n")); !strings.Contains(s, "second") || strings.Contains(s, "One") {
		t.Errorf("second slide: %q", s)
	}
	// a terminal as wide as the text: nothing to center
	if deck, _ := got.Slides(20, 3); !strings.HasPrefix(stripTest(deck.Slides[0].Lines[1]), "  ") || deck.Slides[0].Lines[0] != "" {
		t.Errorf("narrow: %q", deck.Slides[0].Lines[:2])
	}

	if r := run(t, tty, "--slides", "-s", "two", p); r.code != 0 {
		t.Errorf("section: %+v", r)
	} else if deck, _ := got.Slides(80, 24); len(deck.Slides) != 1 {
		t.Errorf("section slides: %d", len(deck.Slides))
	}
	if r := run(t, nil, "--slides", p); r.code != 2 || !strings.Contains(r.errOut, "needs a terminal") {
		t.Errorf("not a terminal: %+v", r)
	}
	for _, args := range [][]string{{"--slides", p, p}, {"--slides", "--html", "-f", p}, {"--slides", "--toc", p}} {
		if r := run(t, tty, args...); r.code != 2 {
			t.Errorf("%v: %+v", args, r)
		}
	}
	if r := run(t, tty, "--slides", p+".missing"); r.code != 1 || !strings.Contains(r.errOut, "missing") {
		t.Errorf("missing file: %+v", r)
	}
	r = run(t, func(e *Env) {
		tty(e)
		e.View = func(view.Options) error { return errors.New("no tty") }
	}, "--slides", p)
	if r.code != 1 || !strings.Contains(r.errOut, "no tty") {
		t.Errorf("viewer error: %+v", r)
	}
	if r := run(t, tty, "--slides"); r.code != 0 || got.Start != "" {
		t.Errorf("stdin: %+v", r)
	}
}

func TestSlidePauses(t *testing.T) {
	p := writeFile(t, "deck.md", "# One\n\n<!-- pause -->\n\nrevealed\n")
	var got view.Options
	r := run(t, func(e *Env) {
		e.StdoutTTY, e.Cols, e.Rows = true, 100, 30
		e.View = func(o view.Options) error { got = o; return nil }
	}, "--slides", p)
	if r.code != 0 {
		t.Fatalf("slides: %+v", r)
	}
	deck, err := got.Slides(100, 30)
	if err != nil || len(deck.Slides) != 1 || len(deck.Slides[0].Steps) != 1 {
		t.Fatalf("steps: %v %v", deck, err)
	}
	// the step ends after the title and moves down with the centered slide
	page := deck.Slides[0]
	shown := stripTest(strings.Join(page.Lines[:page.Steps[0]], "\n"))
	if page.Steps[0] <= page.Headings[0].Line || strings.Contains(shown, "revealed") {
		t.Errorf("first step: %q", shown)
	}
	short, _ := got.Slides(100, 3) // too short to move down
	top := short.Slides[0]
	if page.Steps[0]-top.Steps[0] != page.Headings[0].Line-top.Headings[0].Line || page.Headings[0].Line == top.Headings[0].Line {
		t.Errorf("step not moved with the slide: %d %d", page.Steps[0], top.Steps[0])
	}
}

func TestDeckFooter(t *testing.T) {
	long := strings.Repeat("x", 300)
	for src, want := range map[string]string{
		"# no front matter\n":                                     "",
		"---\ntitle: Talk\nauthor: 'Ana'\n---\n# x\n":             "Talk · Ana",
		"---\nauthor: Ana # me\ndate: 2026\n---\n":                "Ana",
		"---\ntitle: \"A \x1b[31m\tB\"\nfooter: Conf 2026\n---\n": "Conf 2026",
		"---\ntitle: \"A \x1b[31m\tB\"\n---\n":                    "A [31m B",
		"---\ntitle: " + long + "\n---\n":                         long[:maxFrontValue],
		"---\nfooter: false\n---\n":                               "<hidden>",
		"---\nfooter: Off\n---\n":                                 "<hidden>",
		"---\ntitle: \"A # b\" # note\n---\n":                     "A # b",
		"---\ntitle: é" + strings.Repeat("é", 1<<20) + "\n---\n":  strings.Repeat("é", maxFrontValue),
		"---\nfooter: \"\"\n---\n":                                "",
	} {
		front := ""
		if c := md.Parse(src, md.GFM).FirstChild; c != nil && c.Type == md.FrontMatter {
			front = c.Literal
		}
		text, hide := deckFooter(front)
		if hide {
			text = "<hidden>"
		}
		if text != want {
			t.Errorf("%q: %q, want %q", src, text, want)
		}
	}
	// the viewer gets it with the slides
	p := writeFile(t, "deck.md", "---\ntitle: Talk\n---\n# One\n")
	var got view.Options
	run(t, func(e *Env) {
		e.StdoutTTY, e.Cols, e.Rows = true, 100, 30
		e.View = func(o view.Options) error { got = o; return nil }
	}, "--slides", p)
	if deck, err := got.Slides(100, 30); err != nil || deck.Footer != "Talk" {
		t.Errorf("deck footer: %+v %v", deck, err)
	}
	// a section keeps the front matter's footer
	run(t, func(e *Env) {
		e.StdoutTTY, e.Cols, e.Rows = true, 100, 30
		e.View = func(o view.Options) error { got = o; return nil }
	}, "--slides", "-s", "one", p)
	if deck, err := got.Slides(100, 30); err != nil || deck.Footer != "Talk" {
		t.Errorf("section footer: %+v %v", deck, err)
	}
}

func TestFolderOpensPicker(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "notes.md"), []byte("# Notes\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var got *view.Options
	viewer := func(e *Env) {
		e.StdoutTTY, e.Cols, e.Rows = true, 100, 40
		e.View = func(o view.Options) error { got = &o; return nil }
	}
	// a short listing still opens the viewer, where the picker lists it
	if r := run(t, viewer, dir); r.code != 0 || r.out != "" || got == nil || got.Start != dir || got.Root != dir {
		t.Fatalf("folder: %+v %+v", r, got)
	}
	// a short document is printed; a long one's picker lists its folder
	got = nil
	short := filepath.Join(dir, "notes.md")
	if r := run(t, viewer, short); got != nil || !strings.Contains(r.out, "Notes") {
		t.Errorf("short document: %+v", got)
	}
	if r := run(t, viewer, "--view", short); r.code != 0 || got == nil || got.Root != dir {
		t.Errorf("document root: %+v", got)
	}
	got = nil
	if r := run(t, viewer, "--view", short, short); r.code != 0 || got == nil || got.Root != "." {
		t.Errorf("several documents: %+v", got)
	}
	// not a terminal: the listing is printed
	got = nil
	if r := run(t, nil, dir); got != nil || !strings.Contains(r.out, "notes.md") {
		t.Errorf("piped folder: %q", r.out)
	}
}

// --base resolves the relative links of standard input only, and refuses
// anything but a plain http(s) URL without echoing it.
func TestBase(t *testing.T) {
	const base = "https://example.com/docs/README.md"
	stdin := func(src string) func(*Env) {
		return func(e *Env) { e.Stdin = strings.NewReader(src) }
	}
	r := run(t, stdin("[g](guide.md) [a](#x)"), "--base", base, "-P", "-c", "never")
	if r.code != 0 || !strings.Contains(r.out, "g (https://example.com/docs/guide.md) a") {
		t.Errorf("stdin: %+v", r)
	}
	r = run(t, stdin("[g](guide.md) ![i](i.png)"), "--base", base, "--html")
	if r.code != 0 || !strings.Contains(r.out, `href="https://example.com/docs/guide.md"`) || !strings.Contains(r.out, `src="i.png"`) {
		t.Errorf("html: %+v", r)
	}
	// with a file too, only standard input is resolved against the URL
	p := writeFile(t, "local.md", "[l](other.md)")
	r = run(t, stdin("[g](guide.md)"), "--base", base, "-P", "-c", "never", "-", p)
	if r.code != 0 || !strings.Contains(r.out, "https://example.com/docs/guide.md") || !strings.Contains(r.out, "l (other.md)") {
		t.Errorf("stdin and a file: %+v", r)
	}
	for _, bad := range []string{
		"javascript:alert(1)", "file:///etc/passwd", "data:text/html,x", "ftp://h/x",
		"https://user:pw@example.com/", "https:opaque", "http:///nohost", "example.com/README.md",
		"https://example.com/\x1b]8;;evil\x07", "https://example.com/\u202e", "https://example.com/\x9b", "https://exa%E2%80%AEmple.com/",
		"https://example.com/" + strings.Repeat("a", 3000),
	} {
		r := run(t, nil, "--base", bad)
		if r.code != 2 || !strings.Contains(r.errOut, "--base") || strings.ContainsAny(r.errOut, "\x1b\x07\u202e") || strings.Contains(r.errOut, "evil") {
			t.Errorf("--base %q: %+v", bad, r)
		}
	}
	if r := run(t, nil, "--base", base, p); r.code != 2 || !strings.Contains(r.errOut, "standard input") {
		t.Errorf("--base with only files: %+v", r)
	}
	if r := run(t, nil, "--base", ""); r.code != 2 || !strings.Contains(r.errOut, "--base needs a URL") {
		t.Errorf("empty --base (an unset variable): %+v", r)
	}
	// the document's images are on the web: a path is not read locally
	img, err := filepath.Abs("../../testdata/gradient.png")
	if err != nil {
		t.Fatal(err)
	}
	src := stdin("![pic](" + img + ")")
	if r := run(t, src, "-P", "-c", "always", "-i", "blocks"); !strings.Contains(r.out, "▀") && !strings.Contains(r.out, "▄") {
		t.Fatalf("image not drawn without --base: %q", r.out)
	}
	if r := run(t, src, "--base", base, "-P", "-c", "always", "-i", "blocks"); strings.Contains(r.out, "▀") || strings.Contains(r.out, "▄") {
		t.Errorf("image read from disk with --base: %q", r.out)
	}
	// slides resolve standard input against the base too
	var got view.Options
	tty := func(e *Env) {
		e.Stdin = strings.NewReader("# One\n\n[g](guide.md)\n")
		e.StdoutTTY, e.Cols, e.Rows = true, 100, 30
		e.View = func(o view.Options) error { got = o; return nil }
	}
	if r := run(t, tty, "--slides", "--base", base); r.code != 0 || got.Slides == nil {
		t.Fatalf("slides: %+v", r)
	}
	if deck, err := got.Slides(100, 30); err != nil || len(deck.Slides[0].Links) != 1 || deck.Slides[0].Links[0].Href != "https://example.com/docs/guide.md" {
		t.Errorf("slide links: %v", err)
	}
}

func TestAutoThemeBackground(t *testing.T) {
	asked := 0
	var waited time.Duration
	terminal := func(light, ok bool, vars map[string]string) func(*Env) {
		return func(e *Env) {
			e.StdinTTY, e.StdoutTTY, e.Cols, e.Rows = true, true, 80, 24
			e.Getenv = envMap(vars)
			e.LightBackground = func(silent time.Duration) (bool, bool) {
				asked++
				waited = silent
				return light, ok
			}
		}
	}
	// redirected: on a light terminal, with standard input or output not on it
	redirected := func(stdin, stdout bool) func(*Env) {
		return func(e *Env) {
			terminal(true, true, nil)(e)
			e.StdinTTY, e.StdoutTTY = stdin, stdout
		}
	}
	const notAsked = "(auto: the terminal was not asked)"
	for _, tc := range []struct {
		name  string
		env   func(*Env)
		args  []string
		asked int
		want  string
	}{
		{"light terminal", terminal(true, true, nil), nil, 1, "tokyo-night-day (auto: terminal background, OSC 11)"},
		{"dark terminal", terminal(false, true, nil), nil, 1, "tokyo-night (auto: terminal background, OSC 11)"},
		{"no answer", terminal(true, false, nil), nil, 1, "tokyo-night (auto: no answer from the terminal)"},
		{"COLORFGBG wins", terminal(false, true, map[string]string{"COLORFGBG": "0;15"}), nil, 0, "tokyo-night-day (auto: COLORFGBG)"},
		{"COLORFGBG dark", terminal(true, true, map[string]string{"COLORFGBG": "15;0"}), nil, 0, "tokyo-night (auto: COLORFGBG)"},
		{"COLORFGBG unusable", terminal(true, true, map[string]string{"COLORFGBG": "default;default"}), nil, 1, "tokyo-night-day (auto: terminal background"},
		{"theme chosen", terminal(true, true, nil), []string{"-t", "nord"}, 0, setting("theme", "nord") + "\n"},
		{"KMD_THEME", terminal(true, true, map[string]string{"KMD_THEME": "dracula"}), nil, 0, setting("theme", "dracula") + "\n"},
		{"color never", terminal(true, true, nil), []string{"-c", "never"}, 0, notAsked},
		{"NO_COLOR", terminal(true, true, map[string]string{"NO_COLOR": "1"}), nil, 0, notAsked},
		{"TERM dumb", terminal(true, true, map[string]string{"TERM": "dumb"}), []string{"-c", "always"}, 0, notAsked},
		{"stdin not a terminal", redirected(false, true), nil, 0, notAsked},
		{"stdout not a terminal", redirected(true, false), []string{"-c", "always"}, 0, notAsked},
	} {
		asked = 0
		r := run(t, tc.env, append(tc.args, "--config")...)
		if asked != tc.asked || !strings.Contains(r.out, tc.want) {
			t.Errorf("%s: asked %d times, want %d; want %q in:\n%s", tc.name, asked, tc.asked, tc.want, r.out)
		}
	}
	// --list-themes marks the theme in use, so it asks too
	asked = 0
	run(t, terminal(true, true, nil), "--list-themes")
	if asked != 1 || waited != silentLocal {
		t.Errorf("--list-themes: asked %d times, waiting %v", asked, waited)
	}
	// over SSH the answer takes a round trip: wait longer for it
	waited = 0
	run(t, terminal(true, true, map[string]string{"SSH_CONNECTION": "10.0.0.1 22 10.0.0.2 22"}), "--config")
	if waited != silentSSH {
		t.Errorf("over SSH: waited %v", waited)
	}
	// never for HTML, into a pipe, or to print the usage
	asked = 0
	run(t, terminal(true, true, nil), "--html", "-")
	run(t, redirected(true, false), "-P", "-")
	if r := run(t, terminal(true, true, nil)); r.code != 2 || asked != 0 {
		t.Errorf("asked %d times (exit %d)", asked, r.code)
	}
	// a document on a light terminal is drawn with the light theme, asking once
	light := run(t, terminal(true, true, nil), "-P", "-")
	if asked != 1 {
		t.Errorf("asked %d times for one document", asked)
	}
	dark := run(t, terminal(false, true, nil), "-P", "-")
	if light.out == dark.out || light.code != 0 {
		t.Error("the background did not change the colors")
	}
}

// The viewer's pages carry the Markdown they were rendered from, with the
// titles of several documents, so that the assistant's sections line up
// with the page's headings.
func TestViewerPageSource(t *testing.T) {
	a := writeFile(t, "a.md", "# A\n\ntext\n")
	b := writeFile(t, "b.md", "## B\n")
	var got view.Options
	viewer := func(e *Env) {
		e.StdoutTTY, e.Cols, e.Rows = true, 80, 20
		e.View = func(o view.Options) error { got = o; return nil }
	}
	for _, tc := range []struct {
		args     []string
		source   string
		headings int
	}{
		{[]string{a}, "# A\n\ntext\n", 1},
		// titled with the path, as the outline's headings
		{[]string{a, b}, "# " + mdEscape(a) + "\n\n# A\n\ntext\n\n\n# " + mdEscape(b) + "\n\n## B\n\n\n", 4},
		{[]string{"--section", "A", a}, "", 1},
	} {
		run(t, viewer, append([]string{"--view"}, tc.args...)...)
		p, err := got.Load("", 80)
		if err != nil || p.Source != tc.source || len(p.Headings) != tc.headings || got.First.Source != tc.source {
			t.Errorf("%v: err %v, source %q, %d headings", tc.args, err, p.Source, len(p.Headings))
		}
	}
}
