# Experimental: local AI assistant

> **Warning.** This feature is experimental. It is not in the released
> binaries, it is not covered by the README or the man page, and it may
> change or be removed at any time. Use it only if you build kmd yourself.

The goal is a local AI assistant inside kmd: summaries of a document or of
the section on screen, questions about it, and descriptions of images. The
model runs on your own machine, in a server you install and start; kmd only
talks to it. The plan is tracked in the GitHub issues labelled
[`experimental-ai`](https://github.com/DipaolaFederico/kmd/labels/experimental-ai).

## Status

The build tag, the configuration keys, the CI job, the client in
`internal/ai`, the prompts, the rendering of answers, `--ai-setup`,
`--ai-check`, the summary in the viewer (`s`), questions in the viewer
(`a`), image descriptions in the viewer (`i`) and `--summary`/`--ask`
exist. They stay experimental: see [Graduation](#graduation) for the
evidence and the decision.

## Building

```sh
make build-ai    # bin/kmd-ai, built with -tags kmdai; --version ends in +kmdai
make test-ai     # vet, staticcheck, dead code, race tests, coverage,
                 # govulncheck and gosec with the tag
```

or `go build -tags kmdai .`. A tagged binary is about 1.2 MB larger, as it
links the network client. A build without the tag contains none of this
code and makes no network requests, as the README promises.

## Configuration

In the usual config file (`kmd --config` shows where it is and, in a tagged
build, the effective values):

| Key           | Default                                       | Meaning                       |
|---------------|-----------------------------------------------|-------------------------------|
| `ai`          | `off`                                         | `on` enables the assistant    |
| `ai-url`      | `unix://$XDG_RUNTIME_DIR/kmd-llama.sock`, or `http://127.0.0.1:8091` without `XDG_RUNTIME_DIR` | the local server |
| `ai-key-file` | `~/.config/kmd/ai-key` (honours `XDG_CONFIG_HOME`) | absolute path of the server's API key, if it needs one; a relative path is a config error |
| `ai-max-tokens` | `3072` | the longest summary or answer, reasoning included, in tokens: 256 to 16384 (0 = the default) |

A build without the tag accepts these keys, so one config file serves both,
and prints a one-line notice when `ai = on`.

## Setting up the server

kmd never installs, downloads or starts the model, so a tagged build has
two flags to help (they are not in `--help` or the completions while the
feature is experimental):

- `kmd --ai-setup` prints, for this OS and with the paths of the current
  configuration filled in, how to install llama.cpp (on Linux, which
  release archive to take, with or without a GPU), download the model,
  create the key, and start `llama serve` with the model's options: a
  command line, plus a systemd user unit on Linux or a launchd agent on
  macOS (untested). It runs nothing; the only thing it looks up is where
  `llama` is on `PATH` (an absolute path only). A path with control
  characters is refused. The commands remove a stale socket before
  `llama serve` starts, since it cannot bind one left behind, but only if
  the file there is a socket.
- `kmd --ai-check` connects to the configured server and reports what it
  finds, one line at a time:

  ```
  server   unix:///run/user/1000/kmd-llama.sock (Unix socket)
  health   ok
  model    LiquidAI/LFM3-VL-2B-GGUF:Q4_0
  images   yes
  latency  first token 95ms, 16 tokens 441ms
  ```

  It asks `/health` first, which needs no key, so that "no server" (the
  server is down, or on another socket or port), "something else is
  there" (not HTTP, or no `/health`), "still loading", "wrong or missing
  key" (401) and "no model loaded" each get their own message, naming the
  next step. A model without image support is reported but is not an
  error. Over TCP it says that a socket is safer. The whole check takes
  at most 90 s. The exit status is 0 when the server works, 1 when it
  does not and 2 for a configuration error; it also says when `ai` is
  still `off`.

The reference model is
[LiquidAI/LFM3-VL-2B](https://huggingface.co/LiquidAI/LFM3-VL-2B) (GGUF
`Q4_0`) served by llama.cpp's `llama serve`; measurements on a CPU are in
issue #44.

## In the viewer

With `ai = on`, `s` opens a panel under the page and streams into it a
summary of the document or, when the document is longer than the 32 KiB a
request carries, of the section at the top of the screen (its heading with
everything under it); above the first heading, the document's first
32 KiB. The panel's title says which and, while the answer streams, how
far it has come ("waiting for the local AI…", "thinking…" while the model
reasons before it writes, "writing…") beside a spinner and the seconds
since it was asked; once done, how long it took. The page above keeps
scrolling and its links keep working; `J` and `K` (or the wheel over the
panel) scroll it;
`Esc` or `s` cancels the request and closes the panel, as does opening
another document, and `s` again asks anew (the server's prompt cache makes
a second request about the same text start sooner).

`a` opens a prompt in the status bar, like `/`, for a question of up to
256 characters; `Enter` sends it, about the same text a summary would be
about, and the answer streams into the same panel, in place of what it
held; `Esc` closes the prompt and sends nothing. Each question is asked on
its own: the model does not see earlier questions or answers. `s` over an
answer asks for the summary instead.

In the outline (`t`), `s` and `a` do the same for the section under the
cursor, whatever the document's length: the outline closes and the panel
says which section the answer is about. Opening the outline puts the
cursor on the section at the top of the screen, so `t` `s` summarises it.

`i` describes an image: the one in the same block as the selected link
(`Tab`), else the first image on screen (images in footnotes are left
out), whether it is drawn or shown as its alt text. The panel's title is
`Image:` and its alt text, else its file's name ("inline image" for a
`data:` URI). kmd reads the image with the path rules it follows to draw
it: a local file where it would look for it, or a `data:` URI, never a
URL (and, for standard input read with `--base`, only `data:` URIs). It
reads it when asked even if it is not drawn (an image inside a
paragraph, `--images none`, no colors), since that is when a description
helps most. It sends the file as it is, one image per request, after a
fixed prompt of its own that does not include the document; an image
over 2 MiB is refused before anything is sent. Before each description
kmd asks the server whether its model accepts images (what `--ai-check`
reports as `images`), and when it does not, the status bar says so and
the image is not sent.

Measured for #51 on the machine of #44 with the CUDA build, the
descriptions of the README's screenshots (960×600 to 960×920 PNGs, 21–61
KB) and of a 320×200 fractal took 3.5–5.4 s, the first event arriving
after 30–380 ms; they named the commands, tables, diagrams and text in
them correctly.

Errors, an empty answer and `ai = off` show in the status bar. Summaries
and answers are made from the Markdown source the page was rendered from,
so they are not available for a `--section`.

Measured for #49 on the machine of #44 (Intel Core i9-13900K, NVIDIA RTX
3060 12 GB), with `max_tokens` at 3072, the same six summaries of 1.1 to 22.4 KiB
documents all ended on their own with each build. A GPU build writes 4–5
times faster; `llama serve` puts the whole model on the GPU by itself
(2.6 GB of GPU memory) when the build supports it:

| llama.cpp b12651 build | Generation | Reading the prompt | Tokens written | Answer starts | Summary done |
|---|---|---|---|---|---|
| `ubuntu-x64` (CPU only) | 35–45 tokens/s | ~420 tokens/s | 628–1805 | 11–38 s | 15–56 s |
| `ubuntu-vulkan-x64` | ~180 tokens/s | 4,000–6,900 tokens/s | 775–1908 | 3–8 s | 4–11 s |
| `ubuntu-cuda-13.5-x64` | ~200 tokens/s | ~8,000 tokens/s | 1012–1683 | 4–6 s | 5–9 s |

With Vulkan, the first request after the server started read its prompt
at only 350 tokens/s (a 9.9 KiB document took 16 s) and part of the
attention ran on the CPU; CUDA had neither.

Questions and summaries about the same text send the same request up to
the task, so the server reads the document once: measured for #50 with
the CUDA build, the first event of a question about a 22.4 KiB document
(CONTRIBUTING.md) arrived after 769 ms, and that of a second question
after 82 ms (414 ms and 74 ms for 10.7 KiB); a question after the
summary of the same text started as fast. The wait for the answer itself
is the model's reasoning, which a cache cannot shorten.

Most of the wait is the model's reasoning before it writes the answer.
Rendering the growing answer, which happens at most every 100 ms, took
under 1 ms each time. At 2048 `max_tokens`, the reasoning reached the
limit in two of four summaries on the CPU, which were cut short. A summary
that still reaches the limit, or the 180 s a request may take (a full
3072-token answer needs about 20 tokens/s), is shown as far as it got, and
the status bar says so, naming `ai-max-tokens`: a question that makes the
model reason at length may need more. Past 3072, the time and the bytes a
request may take grow in proportion (8192 tokens: 480 s; 16384: 960 s),
so that a longer answer is not cut short on a slow machine.

## From the command line

For scripts, a tagged build prints a summary or an answer without the
viewer (these flags are not in `--help` or the completions either):

```sh
kmd --summary README.md
kmd --ask "How do I install it?" README.md
kmd --summary --section Security README.md
curl -fsSL https://example.com/README.md | kmd --summary -c never
```

The answer is rendered as Markdown like a document: colored on a
terminal, plain with `-c never` or into a pipe, at `--width`, its links
resolved against the document's folder (or `--base`). The reasoning is
not printed. A document that does not fit in a request (32 KiB) is cut
short, as in the viewer, and a line on standard error says so; a folder
stands for its README (one without a README is refused). The question is
at most 1 KiB, and a longer one is refused rather than cut. They take one
document (or standard input), and not with `--html`, `--toc`,
`--follow`, `--slides`, `--notes` or `--view`. With `--section NAME`
(`-s`) they send only that section, matched as everywhere else in kmd:
from its heading to the next heading of the same or a higher level
(heading-like lines inside code or HTML blocks do not count). The answer
is printed once complete; Ctrl-C (or `timeout`) gives up sooner.

The exit status is 0 for a complete answer; 1 when the server cannot be
reached or fails, writes nothing, or the answer reached `ai-max-tokens` or
the time a request may take (what arrived is printed, and the reason goes
to standard error); 2 for a mistake in the command line, a configuration
error, or `ai = off`.

## Threat model

The document is untrusted, so the model's answer is untrusted too: a hostile
document can steer the model (prompt injection), and #44 showed that it
sometimes succeeds. These are the rules the coming pull requests implement
(#46 to #51):

- **kmd never installs, downloads or starts a model or a server.** The user
  runs the server; kmd is only a client.
- **Loopback only.** kmd connects only to a Unix socket or to `127.0.0.1`,
  `::1` or `localhost` (resolved without DNS), with its own minimal HTTP
  client: no TLS, no proxies, no redirects. The destination comes from the
  configuration, never from a document.
- **The model gets no capabilities.** Requests never contain `tools`; the
  document is sent as delimited data after a fixed system prompt, and the
  task comes last, so that requests about the same text share a prefix the
  server can cache. Control characters are removed from the document and
  the question first; then the `<` of `<document`, `</document` (in any
  case) and of chat-template tokens such as `<|im_end|>` becomes `&lt;`, so
  the text cannot appear to close the document or the user's turn.
- **Every answer is hostile text.** It goes through kmd's Markdown pipeline,
  which removes terminal escapes and unsafe URLs exactly as for documents.
  So is the reasoning. Images in them are never drawn (only their alt
  text), so an answer cannot make kmd read a file; links resolve as the
  document's do. At most 256 KiB of an answer is rendered. An answer
  wrapped whole in a ```` ```markdown ```` block is unwrapped and rendered.
- **Reasoning stays on.** In #44, turning it off made answers less accurate
  and the model easier to steer. It is shown apart from the answer: as
  `reasoning_content` when the server streams it so, and otherwise by
  moving a `<think>…</think>` block at the start of the answer out of it
  (a later `<think>` is text); a block that is never closed holds the rest
  of the stream.
- **Bounded.** Input size, output tokens, response size, line length and
  time are all capped; `Esc` cancels.

  | Limit | Value |
  |-------|-------|
  | Markdown sent (the section on screen, or the whole document when it fits) | 32 KiB after cleaning, cut at a line break; the model is told it was cut |
  | the question | 1 KiB |
  | an image (`i`) | 2 MiB, one per request |
  | `max_tokens` (reasoning and answer) | 3072; `ai-max-tokens` sets 256 to 16384 |
  | connect | 5 s |
  | from sending the request to the end of the headers (or of an error response) | 5 s |
  | between two reads of the body | 60 s (llama.cpp pings every 30 s) |
  | whole exchange | 180 s; past 3072 tokens, in proportion (at most 960 s) |
  | everything read from the server, framing included | 8 MiB, past 3072 tokens in proportion (at most ~43 MiB); an error past it (never a silently cut answer) |
  | a header, chunk-size or event line, or one event's data | 64 KiB |
  | response headers, trailers | 100 lines |

  An answer the server cut off at its token limit is reported as such.
  An `ai-url` with another host, TLS, credentials, a path or a query is a
  configuration error; a redirect is an error.
- **Files.** The only files read are the configured key file and the images
  kmd would already read to draw them.

A Unix socket in `$XDG_RUNTIME_DIR` is the default because only its owner
can create it or connect to it. A loopback TCP port is weaker in both
directions:

- any local user can connect to the server, which is what the optional key
  file is for;
- any local user can listen on the port first, when the server is not
  running, and receive the document and the key. kmd cannot tell from the
  connection who is listening.

kmd sends the key over TCP too. Without `XDG_RUNTIME_DIR` (macOS, for one)
TCP is the default, and there the key is what keeps other local users off
the server; withholding it would make the key useless where it matters
most. A squatter learns a key to the user's own local server, while the
document, the more valuable of the two, would reach it with or without
the key. Checking the listener's owner is possible only on some systems
(`/proc/net/tcp` on Linux) and racy, so kmd does not; instead
`--ai-check` says when the connection is TCP and recommends the socket.

The key file is read only from an absolute path. kmd refuses it unless it
is a regular file of at most 4 KiB that only its owner can read (`chmod
600`; not checked on Windows), holding a single line of printable ASCII
without spaces (it goes into an HTTP header). A missing key file means no
key.

## Graduation

The feature stays behind the tag until a decision, on evidence, to make it
a regular feature (issue #53). This section records the evidence as of
2026-11-29, when every part planned in #44–#52 exists, and the decision.

### Performance

Everything was measured on one machine, the one of #44: a desktop with an
Intel Core i9-13900K, 32 GB of RAM and an NVIDIA RTX 3060 12 GB, running
llama.cpp b12651 and LFM3-VL-2B `Q4_0`, with reasoning on and
`max_tokens` at 3072. The details are in the sections above and in #44.
Times are until the answer is complete. "Starts" is the first token of
the answer, after the model's reasoning.

| Task | CPU-only build | GPU build (Vulkan or CUDA) |
|---|---|---|
| Summary of a whole 1–22 KiB document (`s`) | 15–56 s (starts 11–38 s) | 4–11 s (starts 3–8 s) |
| Summary of one section, ~200 tokens (#44) | ~8 s (starts ~5 s) | — |
| Question, document cached (`a`) | ~12 s (#44; starts ~10.5 s) | 2–11 s; the server reads the cached document in under 100 ms |
| `kmd --summary`, end to end, 4–36 KiB (the 36 KiB one cut to 32) | — | 6.5–8.5 s (measured for #53) |
| Description of an image (`i`) | 5.8–10.1 s (#44: 900×260 and 785×805 PNGs) | 3.5–5.4 s (320×200 to 960×920 PNGs) |

Memory: the server uses about 2.5 GB of RAM on a CPU (#44: 2.46 GB after
loading, 3.05 GB after the runs) and, with a GPU build, 2.2 GB of GPU
memory and 2.1 GB of RAM. kmd itself does not change:

- `make perf` stays under 10 ms with a tagged build, `ai = on` or off
  (p50 5–7 ms on that machine), because a document is rendered the same
  way.
- The released flags (`-trimpath -ldflags '-s -w'`) give a 5.2 MiB tagged
  binary instead of 4.0 MiB. The difference is `internal/ai` (about 1,800
  lines, and 1,500 of tests), the tagged files of `internal/cli` (about
  430 lines) and what they link.

Two cases do not fit the table. A question that makes the model reason
at length can reach `ai-max-tokens` with no answer at all (#82: 64 s on
a GPU that was busy with something else). And with Vulkan, the first
request after the server started read its prompt more than ten times
slower (350 tokens/s).

**Good enough?** On that desktop with its GPU, yes: the answer starts in
3–8 s and is complete in about 10. On its CPU, a summary of a whole
document is too slow to wait for, and the rest takes 6–12 s, which is
usable only when it is worth the wait. Nothing was measured on a laptop,
on macOS or on another GPU, so this says nothing yet about typical
hardware.

### Feedback from real use

So far, the only real use is the maintainer's, on the reference machine,
while #49–#52 were built. That use found and fixed three problems:

- answers cut short at 2048 tokens, which led to `ai-max-tokens` and the
  3072 default (#82);
- that the GPU builds of llama.cpp are much faster, which `--ai-setup`
  now points to (#80);
- a panel that stayed silent while the model reasoned, which now shows a
  spinner and the seconds (#83).

The released binaries do not contain the feature, and nobody else has
used it. There are no reports from other users, other machines (macOS, a
laptop without a GPU), other models or other servers. Ollama, LM Studio
and the other OpenAI-compatible servers that #46 had in mind have not
been tried.

### The network rule

Today the README says that kmd makes no network requests. After
graduation, with `ai` still `off` by default, the README's "Remote
documents" and "Security" sections would read:

> kmd never contacts a remote server. With `ai = on`, it talks only to the
> local AI server you configure, over a Unix socket or a loopback address
> (127.0.0.0/8 or `::1`; `localhost` means 127.0.0.1 and is never looked
> up), and only when you ask: it sends the document you are reading (or,
> when it is too long, the section on screen), the file or standard input
> given to `--summary` or `--ask`, your question, or, for `i`, an image
> file the document references, read with the folder rules kmd follows to
> draw it, even when it is not drawn. It also reads the key file
> `ai-key-file`, if there is one, and sends the key to that server. It
> never installs, downloads or starts a server.

The rule cannot promise *who* the server is. Over loopback TCP, any
local user who binds the port first, while the server is down, receives
what kmd sends, the key included (see "Threat model"); kmd does not check
the owner of a socket outside `$XDG_RUNTIME_DIR` either. The README
should recommend the default socket on machines shared with other users.
Checking a socket's owner before connecting is worth doing before
graduation.

### The client

kmd keeps its own loopback client (`internal/ai/http.go`, `client.go`)
rather than `net/http`. The reasons:

- It can reach only a Unix socket or a loopback address, and what it
  dials is never a host name, so no DNS lookup can happen.
- Every limit is in one place (time, bytes, line length, header count),
  and the fuzz test covers each parser a response meets.
- It has no code for TLS, proxies (none is read from the environment),
  redirects or reused connections. With `net/http`, each of these would
  be a default to turn off, and to keep off as Go changes.

`net/http` would save the few hundred lines of `http.go` and `client.go`.
That trade is not worth it while the client is small, fuzzed and limited
to one server on the same machine.

### What would graduate

Each part graduates in its own `feat` PR, which is its own minor release
(see the checklist in #53):

1. **Summaries and questions in the viewer (`s`, `a`), `--ai-setup` and
   `--ai-check`.** This is the core, and it is the most used.
2. **`--summary` and `--ask`.** These are small, but they make kmd a
   command that scripts run against a server, which is a larger promise
   to keep stable.
3. **Image descriptions (`i`).** They depend on a vision model and on
   llama.cpp's `/props`. If they stay behind, it is under a narrower tag
   such as `kmdai_vision`.

### Decision

**Keep experimental** (2026-11-29). The code and the limits are ready, and
the numbers are good on a GPU. But the evidence comes from a single user
on a single machine with a single server. Graduating would change the
README's central promise about the network for everyone, on the
strength of that one setup.

Revisit graduation, starting with part 1, once all of these hold:

- at least one other person has used a tagged build for four weeks on
  another machine (ideally a laptop with no GPU, and macOS), and has
  reported what they used and what failed, in an issue labelled
  `experimental-ai`. A tagged build is
  `go install -tags kmdai github.com/DipaolaFederico/kmd@latest`, or
  `make build-ai` in a clone;
- `ai-url` has been tried with one other OpenAI-compatible server
  (Ollama, say), and what failed has been fixed;
- kmd checks that a socket outside `$XDG_RUNTIME_DIR` belongs to the user
  (see "The network rule").

Remove the feature instead if no one outside the project has reported
using it by 2027-06-01. The tagged code costs CI time and review on
every change to the viewer.

Until then, tagged builds stay available as they are, the tagged CI job
("Experimental AI (-tags kmdai)") stays a required check, and nothing in
the released binary changes.
