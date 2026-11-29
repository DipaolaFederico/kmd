//go:build kmdai

package cli

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"

	"github.com/DipaolaFederico/kmd/internal/ai"
)

// aiSettings is the resolved experimental AI configuration.
type aiSettings struct {
	on bool
	ai.Config
}

// resolveAI applies the defaults to the ai keys the config file leaves out.
func resolveAI(cfg config, env Env) aiSettings {
	keyFile := cfg.AIKeyFile
	if dir := configDir(env.Getenv); keyFile == "" && dir != "" {
		keyFile = filepath.Join(dir, "ai-key")
	}
	return aiSettings{
		on:     cfg.AI != nil && *cfg.AI,
		Config: ai.Config{URL: firstNonEmpty(cfg.AIURL, ai.DefaultURL(env.Getenv)), KeyFile: keyFile, MaxTokens: cfg.AIMaxTokens},
	}
}

// configKeyWidth is the width of kmd --config's key column: the longest
// key it shows, ai-max-tokens.
const configKeyWidth = len("ai-max-tokens")

// describe adds the AI settings to kmd --config, as configured: a value
// out of range shows as written, and the AI refuses it when used.
func (a aiSettings) describe(eff map[string]string) {
	eff["ai"] = onOff[a.on]
	eff["ai-url"] = a.URL
	eff["ai-key-file"] = firstNonEmpty(a.KeyFile, "(none)")
	eff["ai-max-tokens"] = strconv.Itoa(cmp.Or(a.MaxTokens, ai.DefaultMaxTokens))
}

// aiFlags are the command-line flags of the experimental AI. They exist
// only in this build, and are not in --help or the completions until the
// feature graduates (issue #53).
type aiFlags struct {
	setup, check, summary bool
	ask                   string // the question of --ask
	asking                bool   // --ask was given, even with ""
}

func (f *aiFlags) register(fs *flag.FlagSet) {
	fs.BoolVar(&f.setup, "ai-setup", false, "")
	fs.BoolVar(&f.check, "ai-check", false, "")
	fs.BoolVar(&f.summary, "summary", false, "")
	fs.Func("ask", "", func(q string) error {
		f.ask, f.asking = q, true
		return nil
	})
}

func (f aiFlags) asked() bool { return f.setup || f.check || f.summary || f.asking }

// runAI runs --ai-setup, --ai-check, --summary or --ask and returns the
// exit code.
func runAI(env Env, o options, cfg config, s settings) int {
	f, a := o.ai, s.ai
	if countTrue(f.setup, f.check, f.summary, f.asking) > 1 {
		usageErr(env.Stderr, errors.New("--ai-setup, --ai-check, --summary and --ask are used one at a time"))
		return 2
	}
	if f.summary || f.asking {
		return answer(env, o, s)
	}
	if f.setup {
		// only to fill in the path: LookPath reads PATH and runs nothing. A
		// relative result (ErrDot, or a relative PATH entry) is not one a
		// service could use, and may be a file of the directory kmd runs in.
		llama, err := exec.LookPath("llama")
		if err != nil || !filepath.IsAbs(llama) {
			llama = ""
		}
		if err := ai.Setup(env.Stdout, a.Config, ai.SetupEnv{GOOS: runtime.GOOS, ConfigFile: cfg.path, Llama: llama}); err != nil {
			printErr(env.Stderr, err)
			return 2
		}
		return 0
	}
	c, err := ai.New(a.Config)
	if err != nil {
		printErr(env.Stderr, err)
		return 2
	}
	if !a.on {
		fmt.Fprintln(env.Stdout, "enabled  no: kmd will not use the server until ai = on in the config file")
	}
	if err := c.Check(context.Background(), env.Stdout); err != nil {
		printErr(env.Stderr, err)
		return 1
	}
	return 0
}

// countTrue is the number of v that are true: of the flags given.
func countTrue(v ...bool) int {
	n := 0
	for _, b := range v {
		if b {
			n++
		}
	}
	return n
}
