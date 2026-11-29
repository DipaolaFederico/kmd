//go:build kmdai

package ai

import (
	"bytes"
	"slices"
	"strings"
	"testing"
)

func setup(t *testing.T, cfg Config, env SetupEnv) string {
	t.Helper()
	var b bytes.Buffer
	if err := Setup(&b, cfg, env); err != nil {
		t.Fatalf("Setup(%+v, %+v): %v", cfg, env, err)
	}
	return b.String()
}

func wantAll(t *testing.T, name, got string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(got, w) {
			t.Errorf("%s: lacks %q:\n%s", name, w, got)
		}
	}
}

func wantNone(t *testing.T, name, got string, unwanted ...string) {
	t.Helper()
	for _, u := range unwanted {
		if strings.Contains(got, u) {
			t.Errorf("%s: has %q:\n%s", name, u, got)
		}
	}
}

func TestSetupArgs(t *testing.T) {
	for _, tc := range []struct {
		url, key string
		want     []string
	}{
		{"unix:///run/u/s.sock", "/k", []string{"--host", "/run/u/s.sock", "--api-key-file", "/k", "--no-ui"}},
		{"http://[::1]:8091", "", []string{"--host", "::1", "--port", "8091", "--cors-origins", "localhost", "--no-cors-credentials", "--no-ui"}},
	} {
		ep, err := parseEndpoint(tc.url)
		if err != nil {
			t.Fatal(err)
		}
		args := recipe{ep: ep, cfg: Config{KeyFile: tc.key}}.args()
		want := append(append([]string{"serve", "-hf", modelRef, "--offline"}, tc.want...), modelOptions...)
		if !slices.Equal(args, want) {
			t.Errorf("%s: args\n got %q\nwant %q", tc.url, args, want)
		}
	}
}

func TestSetupLinux(t *testing.T) {
	got := setup(t, Config{URL: "unix:///run/user/1000/kmd-llama.sock", KeyFile: "/home/u/.config/kmd/ai-key"},
		SetupEnv{GOOS: "linux", ConfigFile: "/home/u/.config/kmd/config", Llama: "/home/u/.local/bin/llama"})
	wantAll(t, "linux", got,
		"https://github.com/ggml-org/llama.cpp/releases",
		"ubuntu-cuda one, plus its cudart-", "ubuntu-vulkan", "CPU only",
		"llama download -hf "+modelRef,
		"mkdir -p /home/u/.config/kmd && (umask 077; head -c 32 /dev/urandom | base64 > /home/u/.config/kmd/ai-key)",
		"[ ! -S /run/user/1000/kmd-llama.sock ] || rm -f -- /run/user/1000/kmd-llama.sock; llama serve ",
		`ExecStartPre=/bin/sh -c "[ ! -S \"$$1\" ] || rm -f -- \"$$1\"" sh /run/user/1000/kmd-llama.sock`,
		"ExecStart=/home/u/.local/bin/llama serve ",
		"ExecStopPost=/bin/sh -c ",
		"systemctl --user daemon-reload && systemctl --user enable --now kmd-llama",
		"in /home/u/.config/kmd/config:",
		"ai-url      = unix:///run/user/1000/kmd-llama.sock",
		"ai-key-file = /home/u/.config/kmd/ai-key",
		"kmd --ai-check")
	wantNone(t, "linux", got, "not on PATH", "a Unix socket is safer", "launchctl", "winget")
}

func TestSetupLinuxTCP(t *testing.T) {
	got := setup(t, Config{URL: "http://127.0.0.1:8091"}, SetupEnv{GOOS: "linux"})
	wantAll(t, "linux TCP", got,
		"2. No ai-key-file is configured",
		"   # llama is not on PATH: put its full path below\n",
		"ExecStart=/usr/local/bin/llama serve ",
		"a Unix socket is safer",
		"the config file (kmd --config shows where)")
	wantNone(t, "linux TCP", got, "ExecStartPre", "rm -f", "ai-key-file =")
}

func TestSetupMacOS(t *testing.T) {
	got := setup(t, Config{URL: "http://127.0.0.1:8091", KeyFile: "/Users/u/.config/kmd/ai-key"}, SetupEnv{GOOS: "darwin"})
	wantAll(t, "macOS", got,
		"   brew install llama.cpp\n",
		"~/Library/LaunchAgents/"+agentID+".plist:\n\n   <?xml",
		"<!-- llama is not on PATH: put its full path below -->\n       <string>/opt/homebrew/bin/llama</string>\n       <string>serve</string>\n",
		"launchctl bootstrap gui/$(id -u) ~/Library/LaunchAgents/"+agentID+".plist",
		"a Unix socket is safer")
	wantNone(t, "macOS", got, "/bin/sh", "systemctl")
}

func TestSetupMacOSSocket(t *testing.T) {
	sock := "/Users/u/Library/Application Support/kmd/llama.sock"
	got := setup(t, Config{URL: "unix:///Users/u/Library/Application%20Support/kmd/llama.sock"}, SetupEnv{GOOS: "darwin", Llama: "/opt/homebrew/bin/llama"})
	wantAll(t, "macOS socket", got,
		"--host '"+sock+"'",
		// sh -c script, $0, then the socket as $1
		"<string>/bin/sh</string>\n       <string>-c</string>\n       <string>[ ! -S &#34;$1&#34; ] || rm -f -- &#34;$1&#34;; shift; exec &#34;$@&#34;</string>\n       <string>sh</string>\n       <string>"+sock+"</string>\n       <string>/opt/homebrew/bin/llama</string>\n")
}

func TestSetupWindows(t *testing.T) {
	key := `C:\Users\Ana María O'Neil\.config\kmd\ai-key`
	got := setup(t, Config{URL: "http://[::1]:8091", KeyFile: key}, SetupEnv{GOOS: "windows"})
	q := `'C:\Users\Ana María O''Neil\.config\kmd\ai-key'`
	wantAll(t, "windows", got,
		"   winget install llama.cpp\n",
		`New-Item -ItemType Directory -Force 'C:\Users\Ana María O''Neil\.config\kmd' | Out-Null`,
		"Set-Content -NoNewline "+q,
		"--api-key-file "+q+" --no-ui")
	wantNone(t, "windows", got, "systemctl", "launchctl", "a Unix socket is safer", "umask")
}

// A path is printed into a shell command line and a unit file: quoting must
// keep it one argument, and a unit file must not expand it.
func TestSetupQuoting(t *testing.T) {
	got := setup(t, Config{URL: "unix:///run/u/kmd-llama.sock", KeyFile: `/home/it's $HOME/100%/"k"`}, SetupEnv{GOOS: "linux", Llama: "/opt/llama"})
	wantAll(t, "quoting", got,
		`base64 > '/home/it'\''s $HOME/100%/"k"')`,
		`--api-key-file '/home/it'\''s $HOME/100%/"k"' --no-ui`,
		`--api-key-file "/home/it's $$HOME/100%%/\"k\"" --no-ui`)
	for in, want := range map[string]string{
		"C:/data,x/k":  `'C:/data,x/k'`,        // PowerShell: , makes an array
		"C:/@x":        `'C:/@x'`,              // and @ splats
		"C:/O\u2019N;": "'C:/O\u2019\u2019N;'", // ’ ends a '…' string too
	} {
		if q := psQuote(in); q != want {
			t.Errorf("psQuote(%q) = %s, want %s", in, q, want)
		}
	}
}

func TestParentDir(t *testing.T) {
	for in, want := range map[string]string{"/k": "/", "/a/b": "/a", `C:\a\k`: `C:\a`} {
		if got := parentDir(in); got != want {
			t.Errorf("parentDir(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSetupRejects(t *testing.T) {
	for _, tc := range []struct {
		cfg  Config
		env  SetupEnv
		want string
	}{
		{Config{URL: "http://example.com"}, SetupEnv{GOOS: "linux"}, "ai-url"},
		{Config{URL: "http://127.0.0.1:8091", KeyFile: "/k\x1b[2J"}, SetupEnv{GOOS: "linux"}, "ai-key-file contains control characters"},
		{Config{URL: "http://127.0.0.1:8091"}, SetupEnv{GOOS: "linux", Llama: "/bin/\x07llama"}, "llama contains control characters"},
	} {
		if err := Setup(&bytes.Buffer{}, tc.cfg, tc.env); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("Setup(%+v, %+v) = %v, want %q", tc.cfg, tc.env, err, tc.want)
		}
	}
}
