//go:build kmdai

package ai

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"runtime"
	"time"
)

// seeSetup ends every error that the recipe of kmd --ai-setup fixes.
const seeSetup = " — see kmd --ai-setup"

// pingTokens bounds the tiny request of Check. LFM3-VL reasons first, so
// the answer is usually cut off: the point is the latency, not the text.
const pingTokens = 16

// checkTime bounds the whole of Check, which makes four requests that each
// get limits.total: a diagnostic should not hang for minutes. It leaves
// room for a cold first token. A variable for the tests.
var checkTime = 90 * time.Second

var errCheckTime = errors.New("kmd --ai-check took too long: the server is too slow or stopped responding")

// Check reports, for kmd --ai-check, whether the server answers, which
// model it serves, whether that model accepts images and how long a tiny
// request takes. Each report line is written as soon as it is known; the
// error says what went wrong and what to do next. The server's own words
// reach w only through printable.
func (c *Client) Check(ctx context.Context, w io.Writer) error {
	ctx, cancel := context.WithTimeoutCause(ctx, checkTime, errCheckTime)
	defer cancel()
	err := c.check(ctx, w)
	if err != nil && errors.Is(context.Cause(ctx), errCheckTime) {
		return errCheckTime
	}
	return err
}

func (c *Client) check(ctx context.Context, w io.Writer) error {
	fmt.Fprintf(w, "server   %s\n", c.ep.describe(runtime.GOOS))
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

// describe names the destination for the report, with the advice to use a
// socket when it is TCP.
func (e endpoint) describe(goos string) string {
	if e.network == "unix" {
		return "unix://" + e.address + " (Unix socket)"
	}
	if note := socketAdvice(e, goos); note != "" {
		return "http://" + e.address + " (" + note + seeSetup + ")"
	}
	return "http://" + e.address + " (TCP)"
}

// health asks llama.cpp's /health, which it answers without checking the
// key: a failure here is about the server itself, not the key.
func (c *Client) health(ctx context.Context) error {
	resp, err := c.do(ctx, "GET", "/health", nil)
	if err == nil {
		resp.Close()
		return nil
	}
	var se *statusError
	isStatus := errors.As(err, &se)
	switch {
	case errors.Is(err, ErrUnreachable):
		return fmt.Errorf("no server at %s (%s): is it running, and on this %s?%s", c.ep.address, dialReason(err), c.ep.place(), seeSetup)
	case isStatus && se.code == 401:
		return c.advise(err) // llama.cpp does not, but another server may
	case isStatus && se.code == 503:
		return fmt.Errorf("the server at %s is still loading the model (%s): try again in a moment", c.ep.address, se.message)
	case isStatus, errors.Is(err, errNotHTTP):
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
	var se *statusError
	switch {
	case !errors.As(err, &se) || se.code != 401:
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
