//go:build !kmdai

package cli

import (
	"flag"
	"fmt"

	"github.com/DipaolaFederico/kmd/internal/view"
)

// aiSettings is empty: this kmd was built without the experimental AI,
// which needs -tags kmdai (docs/experimental/ai.md).
type aiSettings struct{}

// resolveAI accepts the ai keys, so one config file serves both builds, and
// says why ai = on has no effect here rather than failing on every run.
func resolveAI(cfg config, env Env) aiSettings {
	if cfg.AI != nil && *cfg.AI {
		fmt.Fprintln(env.Stderr, "kmd: ai = on ignored: this kmd was built without the experimental AI")
	}
	return aiSettings{}
}

// configKeyWidth is the width of kmd --config's key column: the longest
// key it shows ("light-theme", "image-rows") and some room.
const configKeyWidth = 12

// describe adds nothing to kmd --config: the AI does not exist in this build.
func (aiSettings) describe(map[string]string) {}

// aiFlags is empty: --ai-setup, --ai-check, --summary and --ask exist
// only with the AI.
type aiFlags struct{}

func (*aiFlags) register(*flag.FlagSet) {}

func (aiFlags) asked() bool { return false }

// attachAI leaves the viewer without an assistant: s does nothing.
func attachAI(*view.Options, options, settings, string) {}

// runAI never runs: asked is always false.
func runAI(Env, options, config, settings) int { return 0 }
