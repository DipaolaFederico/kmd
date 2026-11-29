//go:build kmdai

package ai

import (
	"bytes"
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

func TestSetupLinux(t *testing.T) {
	got := setup(t, Config{URL: "unix:///run/user/1000/kmd-llama.sock", KeyFile: "/home/u/.config/kmd/ai-key"},
		SetupEnv{GOOS: "linux", ConfigFile: "/home/u/.config/kmd/config", Llama: "/home/u/.local/bin/llama"})
	serve := "serve -hf LiquidAI/LFM3-VL-2B-GGUF:Q4_0 --offline --host /run/user/1000/kmd-llama.sock --api-key-file /home/u/.config/kmd/ai-key --no-ui -c 32768 --temp 0.1 --top-p 1.0 --top-k 50 --min-p 0.0 --repeat-penalty 1.1\n"
	wantAll(t, "linux", got,
		"https://github.com/ggml-org/llama.cpp/releases",
		"llama download -hf LiquidAI/LFM3-VL-2B-GGUF:Q4_0",
		"mkdir -p /home/u/.config/kmd && (umask 077; head -c 32 /dev/urandom | base64 > /home/u/.config/kmd/ai-key)\n",
		"   rm -f /run/user/1000/kmd-llama.sock; llama "+serve,
		"   ExecStartPre=/bin/rm -f /run/user/1000/kmd-llama.sock\n   ExecStart=/home/u/.local/bin/llama "+serve+"   ExecStopPost=/bin/rm -f /run/user/1000/kmd-llama.sock\n",
		"systemctl --user daemon-reload && systemctl --user enable --now kmd-llama\n",
		"in /home/u/.config/kmd/config:\n\n   ai          = on\n   ai-url      = unix:///run/user/1000/kmd-llama.sock\n   ai-key-file = /home/u/.config/kmd/ai-key\n",
		"kmd --ai-check\n")
	if strings.Contains(got, "not on PATH") || strings.Contains(got, "safer than a TCP port") {
		t.Errorf("linux: needless notes:\n%s", got)
	}
}

func TestSetupMacOS(t *testing.T) {
	got := setup(t, Config{URL: "http://127.0.0.1:8091", KeyFile: "/Users/u/.config/kmd/ai-key"}, SetupEnv{GOOS: "darwin"})
	wantAll(t, "macOS", got,
		"   brew install llama.cpp\n",
		"   llama serve -hf LiquidAI/LFM3-VL-2B-GGUF:Q4_0 --offline --host 127.0.0.1 --port 8091 --cors-origins localhost --no-cors-credentials --api-key-file /Users/u/.config/kmd/ai-key --no-ui",
		"~/Library/LaunchAgents/com.github.dipaolafederico.kmd-llama.plist:\n\n   <?xml",
		"       <!-- llama is not on PATH: put its full path below -->\n       <string>/opt/homebrew/bin/llama</string>\n       <string>serve</string>\n",
		"launchctl bootstrap gui/$(id -u) ~/Library/LaunchAgents/com.github.dipaolafederico.kmd-llama.plist\n",
		"A Unix socket is safer than a TCP port",
		"in the config file (kmd --config shows where):")
	if strings.Contains(got, "/bin/sh") {
		t.Errorf("macOS over TCP has no socket to remove:\n%s", got)
	}
}

func TestSetupMacOSSocket(t *testing.T) {
	sock := "/Users/u/Library/Application Support/kmd/llama.sock"
	got := setup(t, Config{URL: "unix:///Users/u/Library/Application%20Support/kmd/llama.sock"}, SetupEnv{GOOS: "darwin", Llama: "/opt/homebrew/bin/llama"})
	wantAll(t, "macOS socket", got,
		"   rm -f '"+sock+"'; llama serve -hf LiquidAI/LFM3-VL-2B-GGUF:Q4_0 --offline --host '"+sock+"' --no-ui",
		"<string>/bin/sh</string>\n       <string>-c</string>\n       <string>rm -f -- &#34;$0&#34; &amp;&amp; exec &#34;$@&#34;</string>\n       <string>"+sock+"</string>\n       <string>/opt/homebrew/bin/llama</string>\n",
		"2. No ai-key-file is configured")
}

func TestSetupWindows(t *testing.T) {
	key := `C:\Users\Ana María O'Neil\.config\kmd\ai-key`
	got := setup(t, Config{URL: "http://[::1]:8091", KeyFile: key}, SetupEnv{GOOS: "windows"})
	wantAll(t, "windows", got,
		"   winget install llama.cpp\n",
		`   New-Item -ItemType Directory -Force 'C:\Users\Ana María O''Neil\.config\kmd' | Out-Null`,
		`Set-Content -NoNewline 'C:\Users\Ana María O''Neil\.config\kmd\ai-key'`,
		`llama serve -hf LiquidAI/LFM3-VL-2B-GGUF:Q4_0 --offline --host ::1 --port 8091 --cors-origins localhost --no-cors-credentials --api-key-file 'C:\Users\Ana María O''Neil\.config\kmd\ai-key' --no-ui`)
	for _, no := range []string{"systemctl", "launchctl", "safer than a TCP port"} {
		if strings.Contains(got, no) {
			t.Errorf("windows: has %q:\n%s", no, got)
		}
	}
}

// A path is printed into a shell command line and a unit file: quoting must
// keep it one argument, and a unit file must not expand it.
func TestSetupQuoting(t *testing.T) {
	got := setup(t, Config{URL: "unix:///run/u/kmd-llama.sock", KeyFile: `/home/it's $HOME/100%/"k"`}, SetupEnv{GOOS: "linux", Llama: "/opt/llama"})
	wantAll(t, "quoting", got,
		`base64 > '/home/it'\''s $HOME/100%/"k"')`,
		`--api-key-file '/home/it'\''s $HOME/100%/"k"' --no-ui`,
		`--api-key-file "/home/it's $$HOME/100%%/\"k\"" --no-ui`)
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
