//go:build kmdai

package ai

import (
	"fmt"
	"html"
	"io"
	"net"
	"strings"
	"unicode"
)

// The reference model and the llama serve options measured in issue #44:
// its context and the sampling parameters LiquidAI recommends for it.
const (
	modelRef = "LiquidAI/LFM3-VL-2B-GGUF:Q4_0"
	agentID  = "com.github.dipaolafederico.kmd-llama"
)

var modelOptions = []string{"-c", "32768", "--temp", "0.1", "--top-p", "1.0", "--top-k", "50", "--min-p", "0.0", "--repeat-penalty", "1.1"}

// SetupEnv is what kmd --ai-setup needs to know about this machine.
type SetupEnv struct {
	GOOS       string // runtime.GOOS
	ConfigFile string // kmd's config file ("" if there is none)
	Llama      string // the full path of llama, "" when it is not on PATH
}

// Setup writes, for kmd --ai-setup, how to install llama.cpp and the model
// and start a server that kmd, with cfg, will find and only its user can
// use. It only writes: kmd never installs, downloads or starts anything.
func Setup(w io.Writer, cfg Config, env SetupEnv) error {
	ep, err := parseEndpoint(cfg.URL)
	if err != nil {
		return err
	}
	for _, p := range [][2]string{{"ai-key-file", cfg.KeyFile}, {"the config file", env.ConfigFile}, {"llama", env.Llama}} {
		if strings.ContainsFunc(p[1], unicode.IsControl) {
			return fmt.Errorf("the path of %s contains control characters", p[0])
		}
	}
	s := recipe{ep: ep, cfg: cfg, env: env, quote: shQuote}
	if env.GOOS == "windows" {
		s.quote = psQuote
	}
	s.write(w)
	return nil
}

type recipe struct {
	ep    endpoint
	cfg   Config
	env   SetupEnv
	quote func(string) string // for the shell the commands are typed in
}

func (s recipe) write(w io.Writer) {
	fmt.Fprint(w, "Set up the local server for kmd's experimental AI. kmd only prints this: it\ninstalls, downloads and starts nothing.\n\n")
	s.install(w)
	s.key(w)
	s.server(w)
	s.config(w)
	fmt.Fprint(w, "5. Check that kmd reaches it:\n\n   kmd --ai-check\n")
}

func (s recipe) install(w io.Writer) {
	fmt.Fprint(w, "1. Install llama.cpp (b11960 or newer) and download the model once:\n\n")
	switch s.env.GOOS {
	case "darwin":
		fmt.Fprint(w, "   brew install llama.cpp\n")
	case "windows":
		fmt.Fprint(w, "   winget install llama.cpp\n")
	default:
		fmt.Fprint(w, "   # the release archive for your platform from\n   # https://github.com/ggml-org/llama.cpp/releases, or brew install llama.cpp\n   # (distribution packages are often too old)\n")
	}
	fmt.Fprintf(w, "   llama download -hf %s     # model and vision projector, ~1.25 GB\n\n", modelRef)
}

func (s recipe) key(w io.Writer) {
	k := s.cfg.KeyFile
	if k == "" {
		fmt.Fprint(w, "2. No ai-key-file is configured, so the server will take no key and any\n   local user can use it. To use one, set ai-key-file to an absolute path\n   in the config file and run kmd --ai-setup again.\n\n")
		return
	}
	fmt.Fprint(w, "2. Create the API key, so that other local users cannot use the server:\n\n")
	dir, q := parentDir(k), s.quote(k)
	if s.env.GOOS == "windows" {
		fmt.Fprintf(w, "   New-Item -ItemType Directory -Force %s | Out-Null\n", s.quote(dir))
		fmt.Fprintf(w, "   $b = [byte[]]::new(32); [Security.Cryptography.RandomNumberGenerator]::Create().GetBytes($b)\n   [Convert]::ToBase64String($b) | Set-Content -NoNewline %s\n\n", q)
		return
	}
	fmt.Fprintf(w, "   mkdir -p %s && (umask 077; head -c 32 /dev/urandom | base64 > %s)\n\n", s.quote(dir), q)
}

// parentDir is filepath.Dir for either kind of separator: the path is for
// the target OS, which in tests is not the one running.
func parentDir(p string) string {
	if i := strings.LastIndexAny(p, `/\`); i > 0 {
		return p[:i]
	}
	return p
}

// args is the llama serve command line, without the program.
func (s recipe) args() []string {
	a := []string{"serve", "-hf", modelRef, "--offline"}
	if s.ep.network == "unix" {
		a = append(a, "--host", s.ep.address)
	} else {
		host, port, _ := net.SplitHostPort(s.ep.address)
		// a web page may call a loopback port: only localhost origins, no cookies
		a = append(a, "--host", host, "--port", port, "--cors-origins", "localhost", "--no-cors-credentials")
	}
	if s.cfg.KeyFile != "" {
		a = append(a, "--api-key-file", s.cfg.KeyFile)
	}
	return append(append(a, "--no-ui"), modelOptions...)
}

func (s recipe) server(w io.Writer) {
	fmt.Fprint(w, "3. Start the server:\n\n   ")
	if s.ep.network == "unix" {
		// llama serve leaves its socket behind, and then cannot bind it again
		fmt.Fprintf(w, "rm -f %s; ", s.quote(s.ep.address))
	}
	fmt.Fprintf(w, "%s\n\n", s.line("llama", s.quote))
	switch s.env.GOOS {
	case "linux":
		s.systemd(w)
	case "darwin":
		s.launchd(w)
	}
	if s.ep.network == "tcp" && s.env.GOOS != "windows" {
		fmt.Fprint(w, "   A Unix socket is safer than a TCP port (docs/experimental/ai.md, \"Threat\n   model\"): set ai-url to unix:// and a path in a directory only you can\n   open, and run kmd --ai-setup again.\n\n")
	}
}

// line is the command line with every argument quoted by q.
func (s recipe) line(program string, q func(string) string) string {
	parts := []string{q(program)}
	for _, a := range s.args() {
		parts = append(parts, q(a))
	}
	return strings.Join(parts, " ")
}

// llama is the full path a service needs, since it does not search PATH,
// and whether it is only a guess because llama is not on PATH.
func (s recipe) llama() (path string, guess bool) {
	switch {
	case s.env.Llama != "":
		return s.env.Llama, false
	case s.env.GOOS == "darwin":
		return "/opt/homebrew/bin/llama", true
	}
	return "/usr/local/bin/llama", true
}

const notOnPath = "llama is not on PATH: put its full path below"

func (s recipe) systemd(w io.Writer) {
	fmt.Fprint(w, "   or let systemd start it when you log in, from\n   ~/.config/systemd/user/kmd-llama.service:\n\n")
	llama, guess := s.llama()
	if guess {
		fmt.Fprintf(w, "   # %s\n", notOnPath)
	}
	fmt.Fprint(w, "   [Unit]\n   Description=Local model server for kmd (llama.cpp, LFM3-VL-2B)\n\n   [Service]\n")
	if s.ep.network == "unix" {
		fmt.Fprintf(w, "   ExecStartPre=/bin/rm -f %s\n", systemdQuote(s.ep.address))
	}
	fmt.Fprintf(w, "   ExecStart=%s\n", s.line(llama, systemdQuote))
	if s.ep.network == "unix" {
		fmt.Fprintf(w, "   ExecStopPost=/bin/rm -f %s\n", systemdQuote(s.ep.address))
	}
	fmt.Fprint(w, "   Restart=on-failure\n\n   [Install]\n   WantedBy=default.target\n\n")
	fmt.Fprint(w, "   systemctl --user daemon-reload && systemctl --user enable --now kmd-llama\n\n")
}

func (s recipe) launchd(w io.Writer) {
	fmt.Fprintf(w, "   or let launchd start it when you log in (untested), from\n   ~/Library/LaunchAgents/%s.plist:\n\n", agentID)
	llama, guess := s.llama()
	var prog []string
	if s.ep.network == "unix" {
		// no shell runs ProgramArguments: sh removes the stale socket, with
		// the path as an argument rather than inside the script
		prog = []string{"/bin/sh", "-c", `rm -f -- "$0" && exec "$@"`, s.ep.address}
	}
	prog = append(append(prog, llama), s.args()...)
	fmt.Fprint(w, "   <?xml version=\"1.0\" encoding=\"UTF-8\"?>\n   <!DOCTYPE plist PUBLIC \"-//Apple//DTD PLIST 1.0//EN\" \"http://www.apple.com/DTDs/PropertyList-1.0.dtd\">\n")
	fmt.Fprintf(w, "   <plist version=\"1.0\">\n   <dict>\n     <key>Label</key><string>%s</string>\n     <key>ProgramArguments</key>\n     <array>\n", agentID)
	for _, a := range prog {
		if a == llama && guess {
			fmt.Fprintf(w, "       <!-- %s -->\n", notOnPath)
		}
		fmt.Fprintf(w, "       <string>%s</string>\n", html.EscapeString(a))
	}
	fmt.Fprint(w, "     </array>\n     <key>RunAtLoad</key><true/>\n     <key>KeepAlive</key><dict><key>SuccessfulExit</key><false/></dict>\n   </dict>\n   </plist>\n\n")
	fmt.Fprintf(w, "   launchctl bootstrap gui/$(id -u) ~/Library/LaunchAgents/%s.plist\n\n", agentID)
}

func (s recipe) config(w io.Writer) {
	where := "the config file (kmd --config shows where)"
	if s.env.ConfigFile != "" {
		where = s.env.ConfigFile
	}
	fmt.Fprintf(w, "4. Turn the assistant on, in %s:\n\n   ai          = on\n   ai-url      = %s\n", where, s.cfg.URL)
	if s.cfg.KeyFile != "" {
		fmt.Fprintf(w, "   ai-key-file = %s\n", s.cfg.KeyFile)
	}
	fmt.Fprintln(w)
}

// plain reports whether s needs no quoting in any of the shells below.
func plain(s string) bool {
	return s != "" && !strings.ContainsFunc(s, func(r rune) bool {
		return !(r < unicode.MaxASCII && (unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune("/._-:+=,@", r)))
	})
}

// shQuote quotes s for a POSIX shell.
func shQuote(s string) string {
	if plain(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// psQuote quotes s for PowerShell, where only ' is special in '…'.
func psQuote(s string) string {
	if plain(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

// systemdQuote quotes s for an Exec line of a unit file, which expands %
// specifiers and $ variables even inside quotes.
func systemdQuote(s string) string {
	s = strings.NewReplacer("%", "%%", "$", "$$").Replace(s)
	if plain(s) {
		return s
	}
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}
