//go:build kmdai

package cli

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestAIConfig(t *testing.T) {
	for _, tc := range []struct {
		body string
		env  map[string]string
		want []string
	}{
		{"", map[string]string{"XDG_RUNTIME_DIR": "/run/u", "XDG_CONFIG_HOME": "/cfg"}, []string{
			setting("ai", "off") + "\n", setting("ai-url", "unix:///run/u/kmd-llama.sock") + "\n", setting("ai-key-file", "/cfg/kmd/ai-key") + "\n",
		}},
		{"", map[string]string{}, []string{setting("ai-url", "http://127.0.0.1:8091") + "\n", setting("ai-key-file", "(none)") + "\n", setting("ai-max-tokens", "3072") + "\n"}},
		{"ai = on\nai-url = http://127.0.0.1:9000\nai-key-file = /k\nai-max-tokens = 8192\n", map[string]string{}, []string{
			setting("ai-max-tokens", "8192") + "\n",
			setting("ai", "on") + "\n", setting("ai-url", "http://127.0.0.1:9000") + "\n", setting("ai-key-file", "/k") + "\n",
		}},
		// out of range: shown as written, refused when the AI is used
		{"ai-max-tokens = 99999\n", map[string]string{}, []string{setting("ai-max-tokens", "99999") + "\n"}},
	} {
		tc.env["KMD_CONFIG"] = writeConfig(t, tc.body)
		r := run(t, func(e *Env) { e.Getenv = envMap(tc.env) }, "--config")
		if r.code != 0 || r.errOut != "" {
			t.Errorf("%q: code %d, stderr %q", tc.body, r.code, r.errOut)
		}
		for _, w := range tc.want {
			if !strings.Contains(r.out, w) {
				t.Errorf("%q: --config lacks %q:\n%s", tc.body, w, r.out)
			}
		}
	}
}

func TestAISetup(t *testing.T) {
	cfg := writeConfig(t, "ai-url = http://127.0.0.1:9000\n")
	r := run(t, func(e *Env) { e.Getenv = envMap(map[string]string{"KMD_CONFIG": cfg}) }, "--ai-setup")
	if r.code != 0 || r.errOut != "" || !strings.Contains(r.out, "--port 9000") || !strings.Contains(r.out, "in "+cfg+":") {
		t.Errorf("--ai-setup: code %d, stderr %q:\n%s", r.code, r.errOut, r.out)
	}
}

// A configuration error is exit status 2 for both flags, before any report.
func TestAIConfigError(t *testing.T) {
	cfg := writeConfig(t, "ai-url = http://example.com\n")
	for _, f := range []string{"--ai-setup", "--ai-check"} {
		r := run(t, func(e *Env) { e.Getenv = envMap(map[string]string{"KMD_CONFIG": cfg}) }, f)
		if r.code != 2 || r.out != "" || !strings.Contains(r.errOut, `kmd: ai-url "http://example.com"`) {
			t.Errorf("%s with a remote ai-url: code %d, stdout %q, stderr %q", f, r.code, r.out, r.errOut)
		}
	}
}

func TestAICheck(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "none.sock")
	for _, tc := range []struct{ body, enabled string }{
		{"", "enabled  no: kmd will not use the server until ai = on in the config file\n"},
		{"ai = on\n", ""},
	} {
		cfg := writeConfig(t, tc.body+"ai-url = unix://"+sock+"\n")
		r := run(t, func(e *Env) { e.Getenv = envMap(map[string]string{"KMD_CONFIG": cfg}) }, "--ai-check")
		if r.code != 1 || r.out != tc.enabled+"server   unix://"+sock+" (Unix socket)\n" || !strings.HasPrefix(r.errOut, "kmd: no server at "+sock) {
			t.Errorf("--ai-check %q: code %d, stdout %q, stderr %q", tc.body, r.code, r.out, r.errOut)
		}
	}
}
