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

// modelRef is the reference model (issue #44), as llama serve -hf names it.
const modelRef = "LiquidAI/LFM3-VL-2B-GGUF:Q4_0"

// modelOptions are the llama serve options measured in #44: the context and
// the sampling parameters LiquidAI recommends for the model.
var modelOptions = []string{"-c", "32768", "--temp", "0.1", "--top-p", "1.0", "--top-k", "50", "--min-p", "0.0", "--repeat-penalty", "1.1"}

// agentID names the launchd agent and its plist file.
const agentID = "com.github.dipaolafederico.kmd-llama"

// SetupEnv is what kmd --ai-setup needs to know about this machine.
type SetupEnv struct {
	GOOS       string // runtime.GOOS
	ConfigFile string // kmd's config file ("" if there is none)
	Llama      string // the absolute path of llama, "" when it is not on PATH
}

// Setup writes, for kmd --ai-setup, how to install llama.cpp and the model
// and start a server that kmd, with cfg, will find and only its user can
// use. It only writes: kmd never installs, downloads or starts anything.
func Setup(w io.Writer, cfg Config, env SetupEnv) error {
	ep, err := parseEndpoint(cfg.URL)
	if err != nil {
		return err
	}
	for _, p := range []struct{ name, path string }{
		{"ai-key-file", cfg.KeyFile}, {"the config file", env.ConfigFile}, {"llama", env.Llama},
	} {
		if strings.ContainsFunc(p.path, unicode.IsControl) {
			return fmt.Errorf("the path of %s contains control characters", p.name)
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

const setupIntro = `Set up the local server for kmd's experimental AI. kmd only prints this: it
installs, downloads and starts nothing.

`

func (s recipe) write(w io.Writer) {
	fmt.Fprint(w, setupIntro)
	s.install(w)
	s.key(w)
	s.server(w)
	s.config(w)
	fmt.Fprint(w, "5. Check that kmd reaches it:\n\n   kmd --ai-check\n")
}

// linuxInstall points at the release archives. The plain one runs on the
// CPU only: with a GPU, the cuda or vulkan one wrote 4–5 times faster and
// summarised 3–6 times sooner (docs/experimental/ai.md, "In the viewer"),
// and llama serve puts the whole model on the GPU by itself.
const linuxInstall = `   # the release archive for your platform from
   # https://github.com/ggml-org/llama.cpp/releases: with an NVIDIA GPU the
   # ubuntu-cuda one, plus its cudart-… archive unpacked in the same folder;
   # with another GPU the ubuntu-vulkan one; else ubuntu-x64 (CPU only, much
   # slower). Or brew install llama.cpp (distribution packages are often
   # too old)
`

func (s recipe) install(w io.Writer) {
	fmt.Fprint(w, "1. Install llama.cpp (b11960 or newer) and download the model once:\n\n")
	switch s.env.GOOS {
	case "darwin":
		fmt.Fprint(w, "   brew install llama.cpp\n")
	case "windows":
		fmt.Fprint(w, "   winget install llama.cpp\n")
	default:
		fmt.Fprint(w, linuxInstall)
	}
	fmt.Fprintf(w, "   llama download -hf %s     # model and vision projector, ~1.25 GB\n\n", modelRef)
}

const noKey = `2. No ai-key-file is configured, so the server will take no key and any
   local user can use it. To use one, set ai-key-file to an absolute path
   in the config file and run kmd --ai-setup again.

`

// windowsKey writes 32 random bytes, in base64, to the file (second %s) in
// the directory (first %s). Untested; meant for Windows PowerShell 5.1 and 7.
const windowsKey = `   New-Item -ItemType Directory -Force %s | Out-Null
   $b = [byte[]]::new(32); [Security.Cryptography.RandomNumberGenerator]::Create().GetBytes($b)
   [Convert]::ToBase64String($b) | Set-Content -NoNewline %s

`

func (s recipe) key(w io.Writer) {
	k := s.cfg.KeyFile
	if k == "" {
		fmt.Fprint(w, noKey)
		return
	}
	fmt.Fprint(w, "2. Create the API key, so that other local users cannot use the server:\n\n")
	if s.env.GOOS == "windows" {
		fmt.Fprintf(w, windowsKey, s.quote(parentDir(k)), s.quote(k))
		return
	}
	fmt.Fprintf(w, "   mkdir -p %s && (umask 077; head -c 32 /dev/urandom | base64 > %s)\n\n", s.quote(parentDir(k)), s.quote(k))
}

// parentDir is filepath.Dir for either kind of separator: the path is for
// the target OS, which in tests is not the one running.
func parentDir(p string) string {
	i := strings.LastIndexAny(p, `/\`)
	if i <= 0 {
		return p[:i+1] // "/" for "/k"; "" cannot happen: the path is absolute
	}
	return p[:i]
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

// removeSocket is a POSIX shell script that deletes a stale socket at $1:
// llama serve leaves its socket behind, and then cannot bind it again. It
// deletes only a socket, in case ai-url names some other file by mistake,
// and succeeds when there is none.
const removeSocket = `[ ! -S "$1" ] || rm -f -- "$1"`

func (s recipe) server(w io.Writer) {
	fmt.Fprint(w, "3. Start the server:\n\n   ")
	if s.ep.network == "unix" && s.env.GOOS != "windows" {
		sock := s.quote(s.ep.address)
		fmt.Fprintf(w, "[ ! -S %s ] || rm -f -- %s; ", sock, sock)
	}
	fmt.Fprintf(w, "%s\n\n", s.line("llama", s.quote))
	switch s.env.GOOS {
	case "linux":
		s.systemd(w)
	case "darwin":
		s.launchd(w)
	}
	if note := socketAdvice(s.ep, s.env.GOOS); note != "" {
		fmt.Fprintf(w, "   %s: set ai-url to unix:// and a path in a\n   directory only you can open, and run kmd --ai-setup again.\n\n", note)
	}
}

// socketAdvice is the advice, shared by --ai-setup and --ai-check, to use
// a socket instead of TCP (docs/experimental/ai.md, "Threat model"), or ""
// where it does not apply: on a socket already, or on Windows, where the
// recipe is TCP only.
func socketAdvice(ep endpoint, goos string) string {
	if ep.network != "tcp" || goos == "windows" {
		return ""
	}
	return "TCP: another local user can take this port while the server is down; a Unix socket is safer"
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

// systemdUnit is the unit file: the stale-socket lines (first and third
// %s, or "") around the ExecStart command (second %s).
const systemdUnit = `   [Unit]
   Description=Local model server for kmd (llama.cpp, LFM3-VL-2B)

   [Service]
%s   ExecStart=%s
%s   Restart=on-failure

   [Install]
   WantedBy=default.target

   systemctl --user daemon-reload && systemctl --user enable --now kmd-llama

`

func (s recipe) systemd(w io.Writer) {
	fmt.Fprint(w, "   or let systemd start it when you log in, from\n   ~/.config/systemd/user/kmd-llama.service:\n\n")
	llama, guess := s.llama()
	if guess {
		fmt.Fprintf(w, "   # %s\n", notOnPath)
	}
	var pre, post string
	if s.ep.network == "unix" {
		rm := "/bin/sh -c " + systemdQuote(removeSocket) + " sh " + systemdQuote(s.ep.address)
		pre, post = "   ExecStartPre="+rm+"\n", "   ExecStopPost="+rm+"\n"
	}
	fmt.Fprintf(w, systemdUnit, pre, s.line(llama, systemdQuote), post)
}

// The launchd agent, around its ProgramArguments.
const (
	plistHead = `   <?xml version="1.0" encoding="UTF-8"?>
   <!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
   <plist version="1.0">
   <dict>
     <key>Label</key><string>` + agentID + `</string>
     <key>ProgramArguments</key>
     <array>
`
	plistTail = `     </array>
     <key>RunAtLoad</key><true/>
     <key>KeepAlive</key><dict><key>SuccessfulExit</key><false/></dict>
   </dict>
   </plist>

   launchctl bootstrap gui/$(id -u) ~/Library/LaunchAgents/` + agentID + `.plist

`
)

func (s recipe) launchd(w io.Writer) {
	fmt.Fprintf(w, "   or let launchd start it when you log in (untested), from\n   ~/Library/LaunchAgents/%s.plist:\n\n", agentID)
	fmt.Fprint(w, plistHead)
	str := func(a string) { fmt.Fprintf(w, "       <string>%s</string>\n", html.EscapeString(a)) }
	if s.ep.network == "unix" {
		// no shell runs ProgramArguments: sh removes the stale socket, with
		// the path as an argument rather than inside the script
		for _, a := range []string{"/bin/sh", "-c", removeSocket + `; shift; exec "$@"`, "sh", s.ep.address} {
			str(a)
		}
	}
	llama, guess := s.llama()
	if guess {
		fmt.Fprintf(w, "       <!-- %s -->\n", notOnPath)
	}
	str(llama)
	for _, a := range s.args() {
		str(a)
	}
	fmt.Fprint(w, plistTail)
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
// Not ',' or '@': PowerShell builds arrays and splats with them.
func plain(s string) bool {
	return s != "" && !strings.ContainsFunc(s, func(r rune) bool {
		return !(r < unicode.MaxASCII && (unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune("/._-:+=", r)))
	})
}

// shQuote quotes s for a POSIX shell: in '…' only ' is special.
func shQuote(s string) string {
	if plain(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// psQuotes are the characters PowerShell takes for ' in a '…' string.
var psQuotes = strings.NewReplacer("'", "''", "\u2018", "\u2018\u2018", "\u2019", "\u2019\u2019", "\u201a", "\u201a\u201a", "\u201b", "\u201b\u201b")

// psQuote quotes s for PowerShell, doubling each kind of single quote.
func psQuote(s string) string {
	if plain(s) {
		return s
	}
	return "'" + psQuotes.Replace(s) + "'"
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
