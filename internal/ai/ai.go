//go:build kmdai

// Package ai is kmd's experimental local AI assistant. It is compiled only
// with -tags kmdai, so the released binary never contains it and keeps its
// promise of making no network requests. kmd talks only to a model server
// the user runs on the same machine; it never installs, downloads or starts
// one. See docs/experimental/ai.md.
package ai

import (
	"fmt"
	"net/url"
	"path/filepath"
)

// Config says where the local model server is and how to authenticate.
type Config struct {
	// URL is unix:///path/to/socket or http://127.0.0.1:PORT.
	URL string
	// KeyFile is the absolute path of the server's API key ("" = none).
	KeyFile string
	// MaxTokens is the max_tokens of a summary or an answer, reasoning
	// included (0 = DefaultMaxTokens).
	MaxTokens int
}

// DefaultMaxTokens is Config.MaxTokens when it is not set: reasoning plus
// answer reached 1,388 tokens in #44, and reached 2048 in two of four
// summaries in the viewer (#49), which were cut short. At the slowest rate
// seen on the machine of #44 (~32 tokens/s end to end), 3072 take ~100 s,
// within limits.total.
const DefaultMaxTokens = 3072

// The range of Config.MaxTokens. Below 256 the reasoning alone uses it up;
// above 16384, with the 32 KiB of a request (~9.5K tokens), the context of
// 32768 tokens that --ai-setup gives the server would not hold the answer.
const (
	minMaxTokens = 256
	maxMaxTokens = 16384
)

// maxTokens is c.MaxTokens with its default, or an error out of range.
func (c Config) maxTokens() (int, error) {
	switch n := c.MaxTokens; {
	case n == 0:
		return DefaultMaxTokens, nil
	case n < minMaxTokens || n > maxMaxTokens:
		return 0, fmt.Errorf("ai-max-tokens %d is out of range (%d to %d)", n, minMaxTokens, maxMaxTokens)
	default:
		return n, nil
	}
}

// EffectiveMaxTokens is the max_tokens a Client of c sends, for kmd
// --config; DefaultMaxTokens when c's is out of range, which New refuses.
func (c Config) EffectiveMaxTokens() int {
	if n, err := c.maxTokens(); err == nil {
		return n
	}
	return DefaultMaxTokens
}

// fallbackURL is used without a per-user runtime directory for a socket.
// Not 8080: other software often takes it.
const fallbackURL = "http://127.0.0.1:8091"

// DefaultURL is the server address when ai-url is not set. A Unix socket in
// $XDG_RUNTIME_DIR is preferred: only its owner can create or reach it,
// whereas any local user can listen on, or connect to, a loopback port.
func DefaultURL(getenv func(string) string) string {
	dir := getenv("XDG_RUNTIME_DIR")
	if dir == "" {
		return fallbackURL
	}
	// escaped, so a directory name with '#', '?' or '%' still parses back
	return (&url.URL{Scheme: "unix", Path: filepath.Join(dir, "kmd-llama.sock")}).String()
}
