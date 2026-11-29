package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/DipaolaFederico/kmd/internal/render"
)

// kmd --set KEY=VALUE and --unset KEY edit the config file in place: the
// rest of it, comments included, stays as the user wrote it.

// configKeys are the settings --set offers in the completions. The
// experimental AI's keys work too, but are left out until it graduates.
var configKeys = []string{
	"theme", "dark-theme", "light-theme", "width", "max-width", "color", "images",
	"image-rows", "hyperlinks", "pager", "mouse", "view", "math", "diagrams",
}

// configChange is one --set (value) or --unset (unset) of key.
type configChange struct {
	key, value string
	unset      bool
}

// configEdits are the --set and --unset of a command line, in order.
type configEdits []configChange

// setFlag and unsetFlag add to the same configEdits, so that the changes
// keep the order of the command line: --unset k --set k=v sets k.
type (
	setFlag   struct{ edits *configEdits }
	unsetFlag struct{ edits *configEdits }
)

func (setFlag) String() string   { return "" }
func (unsetFlag) String() string { return "" }

func (f setFlag) Set(s string) error {
	k, v, ok := strings.Cut(s, "=")
	k, v = strings.TrimSpace(k), strings.TrimSpace(v)
	if !ok || k == "" {
		return errors.New("want KEY=VALUE, e.g. --set theme=nord")
	}
	if err := checkConfigValue(v); err != nil {
		return err
	}
	*f.edits = append(*f.edits, configChange{key: k, value: v})
	return nil
}

func (f unsetFlag) Set(k string) error {
	if k = strings.TrimSpace(k); k == "" || strings.ContainsAny(k, "=# \t") {
		return errors.New("want a key, e.g. --unset theme")
	}
	*f.edits = append(*f.edits, configChange{key: k, unset: true})
	return nil
}

// final is the last change of each key, in the order the keys first came.
func (e configEdits) final() []configChange {
	at := map[string]int{}
	var out []configChange
	for _, c := range e {
		if i, ok := at[c.key]; ok {
			out[i] = c
			continue
		}
		at[c.key] = len(out)
		out = append(out, c)
	}
	return out
}

// checkConfigValue refuses a value the config file cannot hold as given:
// one line, and nothing that reads as a comment.
func checkConfigValue(v string) error {
	if strings.IndexFunc(v, unicode.IsControl) >= 0 {
		return errors.New("the value cannot contain control characters")
	}
	if line := "k = " + v; render.StripComment(line) != line {
		return errors.New(`the value cannot contain " #": the file would read the rest as a comment`)
	}
	return nil
}

// editConfig applies the changes to the config file and says what it did.
// The new file is checked as kmd would read it before it replaces the old
// one, so a bad value never reaches the file; the old one may be broken
// (--unset fixes an unknown key).
func editConfig(env Env, edits configEdits) int {
	changes := edits.final()
	path, err := configPath(env.Getenv)
	if err == nil && path == "" {
		err = errors.New("no config file: neither XDG_CONFIG_HOME nor HOME is an absolute path")
	}
	if err != nil {
		printErr(env.Stderr, err)
		return 2
	}
	if path, err = saveConfig(path, changes, func(cfg config) error {
		_, err := resolve(options{explicitFlag: map[string]bool{}}, cfg, env)
		return err
	}); err != nil {
		printErr(env.Stderr, err)
		return 2
	}
	fmt.Fprintf(env.Stdout, "%s:\n", path)
	for _, c := range changes {
		if c.unset {
			fmt.Fprintf(env.Stdout, "  %s removed (default)\n", c.key)
		} else {
			fmt.Fprintf(env.Stdout, "  %s\n", configLine(c))
		}
	}
	return 0
}

// saveConfig edits the file at path, or the one its symbolic link points
// to (a config kept with the user's dotfiles stays a link), and returns
// the file it wrote. check validates the result first.
func saveConfig(path string, changes []configChange, check func(config) error) (string, error) {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	old, mode, err := readConfigFile(path)
	if err != nil {
		return "", err
	}
	data := applyConfigChanges(old, changes)
	cfg, err := parseConfig(path, data)
	if err == nil {
		err = check(cfg)
	}
	if err != nil {
		return "", fmt.Errorf("config file not changed: %w", err)
	}
	return path, replaceFile(path, []byte(data), mode)
}

// readConfigFile returns the config file's text and permissions: none and
// 0600 when it does not exist yet (it may name a pager to run).
func readConfigFile(path string) (string, fs.FileMode, error) {
	data, err := readLimited(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", 0o600, nil
	}
	if err != nil {
		return "", 0, err
	}
	st, err := os.Stat(path)
	if err != nil {
		return "", 0, err
	}
	return string(data), st.Mode().Perm(), nil
}

// applyConfigChanges returns the config text with the changes made, one
// per key: a set replaces the key's first line, keeping its comment, and
// drops its others (the last line would win), or adds a line at the end;
// an unset drops every line of the key. Other lines stay as they are.
func applyConfigChanges(text string, changes []configChange) string {
	want := map[string]configChange{}
	for _, c := range changes {
		want[c.key] = c
	}
	done := map[string]bool{}
	var b strings.Builder
	for _, line := range strings.SplitAfter(text, "\n") {
		body := render.StripComment(strings.TrimSuffix(line, "\n"))
		k, _, _ := strings.Cut(body, "=")
		c, ok := want[strings.TrimSpace(k)]
		switch {
		case !ok:
			b.WriteString(line)
		case !c.unset && !done[c.key]:
			comment := strings.TrimSuffix(line, "\n")[len(body):] // "" or "# …"
			b.WriteString(configLine(c) + strings.TrimRight(" "+comment, " ") + "\n")
			done[c.key] = true
		}
	}
	for _, c := range changes {
		if !c.unset && !done[c.key] {
			if b.Len() > 0 && !strings.HasSuffix(b.String(), "\n") {
				b.WriteByte('\n')
			}
			b.WriteString(configLine(c) + "\n")
		}
	}
	return b.String()
}

// configLine is c as a line of the config file; an empty value is written
// "" (pager = "" disables the pager).
func configLine(c configChange) string {
	if c.value == "" {
		return c.key + ` = ""`
	}
	return c.key + " = " + c.value
}

// replaceFile writes data to path through a temporary file in its folder,
// so that an interrupted write never leaves half a config file.
func replaceFile(path string, data []byte, mode fs.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".config-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer func() { _ = os.Remove(tmp) }() // after a successful rename, nothing is there
	_, err = f.Write(data)
	if err == nil {
		err = f.Chmod(mode)
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
