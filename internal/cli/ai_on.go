//go:build kmdai

package cli

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"runtime"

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
		Config: ai.Config{URL: firstNonEmpty(cfg.AIURL, ai.DefaultURL(env.Getenv)), KeyFile: keyFile},
	}
}

// describe adds the AI settings to kmd --config.
func (a aiSettings) describe(eff map[string]string) {
	eff["ai"] = onOff[a.on]
	eff["ai-url"] = a.URL
	eff["ai-key-file"] = firstNonEmpty(a.KeyFile, "(none)")
}

// aiFlags are the command-line flags of the experimental AI. They exist
// only in this build, and are not in --help or the completions until the
// feature graduates (issue #53).
type aiFlags struct{ setup, check bool }

func (f *aiFlags) register(boolean func(*bool, ...string)) {
	boolean(&f.setup, "ai-setup")
	boolean(&f.check, "ai-check")
}

func (f aiFlags) asked() bool { return f.setup || f.check }

// runAI runs --ai-setup or --ai-check and returns the exit code.
func runAI(env Env, f aiFlags, cfg config, a aiSettings) int {
	if f.setup {
		// only to fill in the path: LookPath reads PATH and runs nothing
		llama, _ := exec.LookPath("llama")
		if err := ai.Setup(env.Stdout, a.Config, ai.SetupEnv{GOOS: runtime.GOOS, ConfigFile: cfg.path, Llama: llama}); err != nil {
			printErr(env.Stderr, err)
			return 2
		}
		return 0
	}
	if !a.on {
		fmt.Fprintln(env.Stdout, "enabled  no: kmd will not use the server until ai = on in the config file")
	}
	if err := ai.Check(context.Background(), a.Config, env.Stdout); err != nil {
		printErr(env.Stderr, err)
		return 1
	}
	return 0
}
