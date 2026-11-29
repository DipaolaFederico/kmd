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
	api "github.com/DipaolaFederico/kmd/render"
)

// kmd --set KEY=VALUE and --unset KEY edit the config file in place: the
// rest of it, comments included, stays as the user wrote it.

// configKeys are the settings --set offers in the completions: those of
// configTemplate, so that a new key is documented and completed at once.
// The experimental AI's keys work too, but are left out until it graduates.
var configKeys = templateKeys(configTemplate)

// templateKeys returns the keys of the "# key = value" lines of template.
func templateKeys(template string) []string {
	var keys []string
	for _, line := range strings.Split(template, "\n") {
		k, _, ok := strings.Cut(strings.TrimPrefix(line, "# "), "=")
		if k = strings.TrimSpace(k); ok && isConfigKey(k) {
			keys = append(keys, k)
		}
	}
	return keys
}

// isConfigKey reports whether k is shaped like a key: lowercase letters,
// digits and dashes. Anything else could add a line to the file, or a
// terminal escape to what kmd prints.
func isConfigKey(k string) bool {
	if k == "" || k[0] < 'a' || k[0] > 'z' {
		return false
	}
	for _, c := range k {
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
			return false
		}
	}
	return true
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
	if !ok || !isConfigKey(k) {
		return errors.New("want KEY=VALUE, e.g. --set theme=nord")
	}
	if err := checkConfigValue(v); err != nil {
		return err
	}
	*f.edits = append(*f.edits, configChange{key: k, value: v})
	return nil
}

func (f unsetFlag) Set(k string) error {
	if k = strings.TrimSpace(k); !isConfigKey(k) {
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

// maxConfigValue bounds a value, far below the 64 KiB a config file may
// hold: a file kmd then refused to read could not be mended with --unset.
const maxConfigValue = 1 << 10

// checkConfigValue refuses a value the config file cannot hold as given:
// one short line, with nothing that reads as a comment and no quote at
// either end, which the file would drop.
func checkConfigValue(v string) error {
	if len(v) > maxConfigValue {
		return fmt.Errorf("the value is longer than %d bytes", maxConfigValue)
	}
	if strings.IndexFunc(v, unicode.IsControl) >= 0 {
		return errors.New("the value cannot contain control characters")
	}
	if strings.Trim(v, `"'`) != v {
		return errors.New("the value cannot start or end with a quote: the file drops them (pager= disables the pager)")
	}
	if line := "k = " + v; render.StripComment(line) != line {
		return errors.New(`the value cannot contain " #": the file would read the rest as a comment`)
	}
	return nil
}

// editConfig applies the changes to the config file and says what it did.
// Each value set is checked as kmd would read it, and only those: a file
// with another mistake can still be edited, and --unset mends one.
func editConfig(env Env, edits configEdits) int {
	changes := edits.final()
	path, err := configPath(env.Getenv)
	if err == nil && path == "" {
		err = errors.New("no config file: neither XDG_CONFIG_HOME nor HOME is an absolute path")
	}
	if err == nil {
		err = checkChanges(changes, render.ThemeDirs(env.Getenv))
	}
	var found map[string]bool
	if err == nil {
		path, found, err = saveConfig(path, changes)
	}
	if err != nil {
		printErr(env.Stderr, fmt.Errorf("config file not changed: %w", err))
		return 2
	}
	fmt.Fprintf(env.Stdout, "%s:\n", path)
	for _, c := range changes {
		switch {
		case !c.unset:
			fmt.Fprintf(env.Stdout, "  %s\n", configLine(c))
		case found[c.key]:
			fmt.Fprintf(env.Stdout, "  %s removed (default)\n", c.key)
		default:
			fmt.Fprintf(env.Stdout, "  %s was not set\n", c.key)
		}
	}
	return 0
}

// checkChanges refuses a value kmd would not accept: what the config file
// accepts, and for the themes one that loads from dirs (or auto).
func checkChanges(changes []configChange, dirs []string) error {
	for _, c := range changes {
		if c.unset {
			continue
		}
		var cfg config
		if err := cfg.set(c.key, c.value); err != nil {
			return err
		}
		switch c.key {
		case "theme", "dark-theme", "light-theme":
			if c.key == "theme" && c.value == "auto" {
				continue
			}
			if _, err := api.LoadTheme(c.value, dirs...); err != nil {
				return fmt.Errorf("%s: %w (see kmd --list-themes)", c.key, err)
			}
		}
	}
	return nil
}

// saveConfig edits the file at path, or the one its symbolic link points
// to (a config kept with the user's dotfiles stays a link), and returns
// the file it wrote and the keys it found there.
func saveConfig(path string, changes []configChange) (string, map[string]bool, error) {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", nil, err
	}
	old, mode, err := readConfigFile(path)
	if err != nil {
		return "", nil, err
	}
	data, found := applyConfigChanges(old, changes)
	if len(data) > maxConfigFile {
		return "", nil, fmt.Errorf("it would be larger than %d KiB", maxConfigFile>>10)
	}
	return path, found, replaceFile(path, []byte(data), mode)
}

// readConfigFile returns the config file's text and permissions: none and
// 0600 when it does not exist yet (it may name a pager to run).
func readConfigFile(path string) (string, fs.FileMode, error) {
	data, err := readConfigText(path)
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

// applyConfigChanges returns the config text with the changes made, and
// the keys it had. changes has one change per key (configEdits.final): a
// set replaces the key's first line, keeping its comment, and drops its
// others (the last line would win), or adds a line at the end; an unset
// drops every line of the key. Other lines stay as they are.
func applyConfigChanges(text string, changes []configChange) (string, map[string]bool) {
	want := map[string]configChange{}
	for _, c := range changes {
		want[c.key] = c
	}
	found := map[string]bool{}
	var b strings.Builder
	for _, line := range strings.SplitAfter(text, "\n") {
		body := render.StripComment(strings.TrimSuffix(line, "\n"))
		k, _, _ := strings.Cut(body, "=")
		c, ok := want[strings.TrimSpace(k)]
		switch {
		case !ok:
			b.WriteString(line)
		case !c.unset && !found[c.key]:
			next := configLine(c)
			if comment := strings.TrimSuffix(line, "\n")[len(body):]; comment != "" {
				next += " " + comment // "# …"
			}
			b.WriteString(next + "\n")
		default:
			// a later line of a key set above, or a line of a key unset: dropped
		}
		if ok {
			found[c.key] = true
		}
	}
	for _, c := range changes {
		if !c.unset && !found[c.key] {
			if b.Len() > 0 && !strings.HasSuffix(b.String(), "\n") {
				b.WriteByte('\n')
			}
			b.WriteString(configLine(c) + "\n")
		}
	}
	return b.String(), found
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
	if err == nil {
		err = f.Sync() // the new file is on disk before it takes the old one's name
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
