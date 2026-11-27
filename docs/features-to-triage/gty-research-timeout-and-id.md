# Deep Research: survive long runs and print the interaction id

- status: **implemented & verified** (`7a3de11`, `f6a4b24` on `main`, 2026-11-27)
- origin: deep research (Fathom campaign, 26 Nov 2026; decided by panel 27 Nov 2026) · 2026-11-27
- audience: anyone running `gty research`
- platforms: n/a
- proposed-by-ai: true
- research: ~/Dev/fathom/docs/deep-research/landscape-2026-11/README.md ("Campaign record")

## What and why
`gty research` gives up after 30 minutes (`cmd/gty/gemapi_cmd.go:45`), but four Deep Research Max runs measured on 26 Nov 2026 took about 36, 44, 44 and 70 minutes; Google's documented ceiling is 60 minutes and one run went past it. Every Max run would therefore time out while Google keeps billing it. The command also never prints the interaction id, so a run that times out or loses its connection cannot be resumed or checked with `gemini-api agent status <id>`. The request and response shapes were fixed in `e2a0262` (agent + steps); these two defects remain.

## Acceptance sketch
- The interaction id prints as soon as the interaction is created, before any polling.
- The default timeout covers a 70-minute Max run, with a flag to override it.
- A timed-out or interrupted run tells the user how to resume or check it by id.
- A test drives a fake run past 30 minutes and asserts no timeout.

## Assumptions made writing this
- Assuming the timeout should sit above the longest observed run (about 70 minutes) rather than at Google's documented 60.
