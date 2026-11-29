//go:build kmdai

package ai

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"time"
)

// seeSetup ends every error that the recipe of kmd --ai-setup fixes.
const seeSetup = " — see kmd --ai-setup"

// pingTokens bounds the tiny request of Check. LFM3-VL reasons first, so
// the answer is usually cut off: the point is the latency, not the text.
const pingTokens = 16

// Check reports, for kmd --ai-check, whether the configured server answers,
// which model it serves, whether that model accepts images and how long a
// tiny request takes. Each report line is written as soon as it is known;
// the error says what went wrong and what to do next. The server's own
// words reach w only through printable.
func Check(ctx context.Context, cfg Config, w io.Writer) error {
	c, err := New(cfg)
	if err != nil {
		return err
	}
	return c.check(ctx, w)
}

func (c *Client) check(ctx context.Context, w io.Writer) error {
	fmt.Fprintf(w, "server   %s\n", c.ep.describe())
	if err := c.health(ctx); err != nil {
		return err
	}
	fmt.Fprintln(w, "health   ok")
	info, err := c.Info(ctx)
	if err != nil {
		return c.advise(err)
	}
	if info.Model == "" {
		return errors.New("the server has no model loaded: start it with the model" + seeSetup)
	}
	fmt.Fprintf(w, "model    %s\n", info.Model)
	if info.Vision {
		fmt.Fprintln(w, "images   yes")
	} else {
		fmt.Fprintln(w, "images   no: describing images needs a vision model with its projector (mmproj)"+seeSetup)
	}
	first, total, err := c.ping(ctx)
	if err != nil {
		return c.advise(err)
	}
	fmt.Fprintf(w, "latency  first token %v, %d tokens %v\n", first.Round(time.Millisecond), pingTokens, total.Round(time.Millisecond))
	return nil
}

// describe names the destination for the report, and warns about TCP:
// docs/experimental/ai.md, "Threat model", explains why a socket is safer.
func (e endpoint) describe() string {
	if e.network == "unix" {
		return "unix://" + e.address + " (Unix socket)"
	}
	return "http://" + e.address + " (TCP: another local user can take this port while the server is down; a Unix socket is safer" + seeSetup + ")"
}

// health asks llama.cpp's /health, which needs no key: a failure here is
// about the server itself, not the key.
func (c *Client) health(ctx context.Context) error {
	resp, err := c.do(ctx, "GET", "/health", nil)
	if err == nil {
		resp.Close()
		return nil
	}
	var se *StatusError
	switch {
	case errors.Is(err, ErrUnreachable):
		return fmt.Errorf("no server at %s (%s): is it running, and on this %s?%s", c.ep.address, dialReason(err), c.ep.place(), seeSetup)
	case errors.As(err, &se) && se.Code == 401:
		return c.advise(err) // llama.cpp does not, but another server may
	case errors.As(err, &se) && se.Code == 503:
		return fmt.Errorf("the server at %s is still loading the model (%s): try again in a moment", c.ep.address, se.Message)
	case errors.As(err, &se), errors.Is(err, errNotHTTP):
		return fmt.Errorf("something at %s answers, but not as llama.cpp's llama serve (%w): check ai-url", c.ep.address, err)
	}
	return err
}

// place is what a user gets wrong when nothing answers.
func (e endpoint) place() string {
	if e.network == "unix" {
		return "socket"
	}
	return "port"
}

// dialReason is the system's reason a connection failed, such as
// "connection refused", without Go's restatement of the address.
func dialReason(err error) string {
	var op *net.OpError
	if errors.As(err, &op) && op.Err != nil {
		return op.Err.Error()
	}
	return "no connection"
}

// advise adds the next step to a refusal of the key.
func (c *Client) advise(err error) error {
	var se *StatusError
	switch {
	case !errors.As(err, &se) || se.Code != 401:
		return err
	case c.key == "":
		return errors.New("the server wants an API key (401): set ai-key-file to the server's --api-key-file" + seeSetup)
	}
	return errors.New("the server refused the key (401): ai-key-file must hold the same key as the server's --api-key-file")
}

// ping sends a tiny chat request and times its first piece and its end.
func (c *Client) ping(ctx context.Context) (first, total time.Duration, err error) {
	start := time.Now()
	err = c.Chat(ctx, Request{
		Messages:  []Message{{Role: "user", Content: "Reply with the word OK."}},
		MaxTokens: pingTokens,
	}, func(Delta) error {
		if first == 0 {
			first = time.Since(start)
		}
		return nil
	})
	if errors.Is(err, ErrTruncated) {
		err = nil // expected: pingTokens is far too few to finish
	}
	return first, time.Since(start), err
}
