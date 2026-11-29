package cli

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// editRun runs kmd with args against the config file at cfg, with the
// environment variables of env (in pairs) too.
func editRun(t *testing.T, cfg string, args []string, env ...string) result {
	t.Helper()
	m := map[string]string{"KMD_CONFIG": cfg}
	for i := 0; i+1 < len(env); i += 2 {
		m[env[i]] = env[i+1]
	}
	return run(t, func(e *Env) { e.Getenv = envMap(m) }, args...)
}

func readText(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestSetCreatesTheConfigFile(t *testing.T) {
	cfg := filepath.Join(t.TempDir(), "kmd", "config")
	r := editRun(t, cfg, []string{"--set", "theme=nord", "--set", " width = 80 "})
	if r.code != 0 || r.errOut != "" || r.out != cfg+":\n  theme = nord\n  width = 80\n" {
		t.Fatalf("code %d, stdout %q, stderr %q", r.code, r.out, r.errOut)
	}
	if got := readText(t, cfg); got != "theme = nord\nwidth = 80\n" {
		t.Errorf("config file %q", got)
	}
	if st, err := os.Stat(cfg); err != nil || runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
		t.Errorf("mode %v, %v: the file may name a pager to run, so only its owner may write it", st.Mode(), err)
	}
}

// The file keeps its comments, other settings and permissions; a key's
// first line is replaced (with its comment), its later ones removed.
func TestSetKeepsTheRestOfTheFile(t *testing.T) {
	cfg := writeConfig(t, "# mine\ntheme = dracula  # dark\nmouse = off\n\ntheme = x\nwidth = 70")
	if err := os.Chmod(cfg, 0o640); err != nil {
		t.Fatal(err)
	}
	r := editRun(t, cfg, []string{"--set", "theme=nord", "--set", "pager=", "--unset", "mouse", "--set", "mouse=on",
		"--set", "max-width=90", "--unset", "width", "--unset", "math"})
	want := cfg + ":\n  theme = nord\n  pager = \"\"\n  mouse = on\n  max-width = 90\n  width removed (default)\n  math was not set\n"
	if r.code != 0 || r.out != want {
		t.Fatalf("code %d, stderr %q, stdout:\n%s", r.code, r.errOut, r.out)
	}
	if got := readText(t, cfg); got != "# mine\ntheme = nord # dark\nmouse = on\n\npager = \"\"\nmax-width = 90\n" {
		t.Errorf("config file:\n%s", got)
	}
	if st, _ := os.Stat(cfg); runtime.GOOS != "windows" && st.Mode().Perm() != 0o640 {
		t.Errorf("mode %v, want the file's own 0640", st.Mode())
	}
	r = editRun(t, cfg, []string{"--config"})
	if !strings.Contains(r.out, setting("theme", "nord")) || !strings.Contains(r.out, setting("pager", "(disabled)")) {
		t.Errorf("kmd --config after --set:\n%s", r.out)
	}
}

// A change kmd would refuse to read never reaches the file.
func TestSetRefusesBadValues(t *testing.T) {
	const body = "theme = nord\n"
	cfg := writeConfig(t, body)
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--set", "theme=nope"}, `config file not changed: theme: unknown theme "nope"`},
		{[]string{"--set", "light-theme=nope"}, `light-theme: unknown theme "nope"`},
		{[]string{"--set", "pager='"}, "cannot start or end with a quote"},
		{[]string{"--set", "pager=" + strings.Repeat("x", maxConfigValue+1)}, "longer than"},
		{[]string{"--set", "# x\npager=sh=1"}, "want KEY=VALUE"},
		{[]string{"--unset", "x\x1b[2J"}, "want a key"},
		{[]string{"--set", "theme=nord", "--config"}, "no other option"},
		{[]string{"--set", "width=-3"}, `invalid number "-3" for width`},
		{[]string{"--set", "colour=always"}, `unknown setting "colour"`},
		{[]string{"--set", "pager=less # x"}, `cannot contain " #"`},
		{[]string{"--set", "pager=a\x1bb"}, "control characters"},
		{[]string{"--set", "theme"}, "want KEY=VALUE"},
		{[]string{"--unset", "a b"}, "want a key"},
		{[]string{"--set", "theme=nord", "README.md"}, "take no file"},
	} {
		r := editRun(t, cfg, tc.args)
		if r.code != 2 || r.out != "" || !strings.Contains(r.errOut, tc.want) {
			t.Errorf("%q: code %d, stdout %q, stderr %q, want %q", tc.args, r.code, r.out, r.errOut, tc.want)
		}
		if got := readText(t, cfg); got != body {
			t.Errorf("%q changed the file to %q", tc.args, got)
		}
	}
}

// --unset mends a file kmd cannot read; --set into a link edits its target.
func TestUnsetMendsAndLinksStay(t *testing.T) {
	cfg := writeConfig(t, "theme = nord\ncolour = always\n")
	if r := editRun(t, cfg, []string{"--set", "width=60"}); r.code != 0 || readText(t, cfg) != "theme = nord\ncolour = always\nwidth = 60\n" {
		t.Errorf("--set beside an unknown key: code %d, stderr %q, file %q", r.code, r.errOut, readText(t, cfg))
	}
	if r := editRun(t, cfg, []string{"--unset", "colour", "--unset", "width"}); r.code != 0 || readText(t, cfg) != "theme = nord\n" {
		t.Errorf("--unset of an unknown key: code %d, stderr %q, file %q", r.code, r.errOut, readText(t, cfg))
	}
	if runtime.GOOS == "windows" {
		return
	}
	link := filepath.Join(t.TempDir(), "config")
	if err := os.Symlink(cfg, link); err != nil {
		t.Fatal(err)
	}
	r := editRun(t, link, []string{"--set", "width=60"})
	if fi, err := os.Lstat(link); r.code != 0 || err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("code %d, stderr %q: the link was replaced", r.code, r.errOut)
	}
	if got := readText(t, cfg); got != "theme = nord\nwidth = 60\n" || !strings.HasPrefix(r.out, cfg+":") {
		t.Errorf("target %q, stdout %q", got, r.out)
	}
}

func TestSetWithoutAConfigFolder(t *testing.T) {
	r := run(t, func(e *Env) { e.Getenv = envMap(map[string]string{"HOME": "relative"}) }, "--set", "theme=nord")
	if r.code != 2 || !strings.Contains(r.errOut, "no config file") {
		t.Errorf("code %d, stderr %q", r.code, r.errOut)
	}
}

// The values set are checked by themselves, not through the environment:
// KMD_THEME neither hides a wrong theme nor blocks another change.
func TestSetIgnoresTheEnvironment(t *testing.T) {
	cfg := writeConfig(t, "")
	if r := editRun(t, cfg, []string{"--set", "theme=bogus"}, "KMD_THEME", "nord"); r.code != 2 {
		t.Errorf("a wrong theme hidden by KMD_THEME: code %d, file %q", r.code, readText(t, cfg))
	}
	if r := editRun(t, cfg, []string{"--set", "width=80"}, "KMD_THEME", "bogus"); r.code != 0 {
		t.Errorf("a wrong KMD_THEME blocks --set width: code %d, stderr %q", r.code, r.errOut)
	}
}

// --set never makes a file kmd would refuse to read as too large.
func TestSetKeepsTheFileSmall(t *testing.T) {
	body := strings.Repeat("# filler\n", maxConfigFile/9)
	cfg := writeConfig(t, body)
	if r := editRun(t, cfg, []string{"--set", "pager=" + strings.Repeat("x", maxConfigValue)}); r.code != 2 ||
		!strings.Contains(r.errOut, "larger than 64 KiB") || readText(t, cfg) != body {
		t.Errorf("code %d, stderr %q", r.code, r.errOut)
	}
}

// The completions offer the keys of the template, and each is a setting.
func TestConfigKeysAreSettings(t *testing.T) {
	want := []string{"theme", "dark-theme", "light-theme", "width", "max-width", "color", "images",
		"image-rows", "hyperlinks", "pager", "mouse", "view", "math", "diagrams"}
	if strings.Join(configKeys, " ") != strings.Join(want, " ") {
		t.Errorf("configKeys = %q", configKeys)
	}
	for _, k := range configKeys {
		var c config
		if err := c.set(k, "x"); err != nil && strings.Contains(err.Error(), "unknown setting") {
			t.Errorf("%s: %v", k, err)
		}
	}
}
