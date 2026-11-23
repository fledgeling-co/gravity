# Gemini agent mechanics, Google conventions and top Terminal-Bench techniques

Dossier local research run `dr_31d44d7b63b4c625` · as of 2026-11-23 · 19 sources, none carrying a readable publication date, so recency is stated per claim where known (source code was read at the commits named). Gathered to extend the Gravity PRD.

## Executive Summary

- (High Confidence) Google now calls `generateContent` legacy and makes the Interactions API the default; the Go SDK ships it as `client.Interactions` (https://aistudio.google.com/docs/llms.txt).
- (High Confidence) Gemini 4 Argon accepts only `low`, `medium` (default) and `high` thinking, ignores sampling parameters, has no explicit caching, caches implicitly at 4,096+ tokens at a 95% discount, and caps synchronous output at 65,536 tokens (https://aistudio.google.com/docs/whats-new-gemini-4-argon.md).
- (High Confidence) Thought signatures must be returned exactly as received; on `generateContent` a missing signature on a step's first function call is a 400, and parallel calls must be returned all-calls-then-all-results (https://aistudio.google.com/docs/thought-signatures.md?generate-content=true).
- (High Confidence) Built-in tools and custom functions combine in one Interactions request on Gemini 3 and 4, and Google advises native tool retrieval past roughly 20–30 tools (https://aistudio.google.com/docs/function-calling.md).
- (High Confidence) Google's open-source Gemini CLI ships a next-speaker check, layered loop detection, compression at 50% of the window into a structured state snapshot, a fast-model edit fixer and a 40,000-character output cap (sources 14–19).
- (Medium Confidence) The strongest published Gemini harness result on Terminal-Bench 2.0 is Terminus-KIRA at 74.8% with Gemini 3.1 Pro; its techniques are native tool calls, a 30 KB cap, marker polling and a double-confirmed completion check (https://github.com/krafton-ai/KIRA).
- (Medium Confidence) Automated harness search found additive changes safe and prompt or completion-flow edits risky (https://arxiv.org/html/2603.28052v1).

## Detailed Findings

### Gemini API mechanics

The Interactions API is the documented default, with `generateContent` retained for existing integrations (https://aistudio.google.com/docs/llms.txt). Interactions chains turns with `previous_interaction_id`, supports stateless use with `store=false` provided every model-generated step is resent exactly as received, and does not store tool declarations, which must accompany every request (https://aistudio.google.com/docs/function-calling.md). Gemini 4 Argon shares one 1,048,576-token window across input, thinking and output; synchronous responses stop at 65,536 tokens, beyond which background long decode returns 64K continuation hops; Google recommends `max_output_tokens` of at least 32,768 and HTTP timeouts of at least 15 minutes for agentic coding; pricing is $2 / $10 per million input / output tokens until 30 November 2026 and $4 / $20 after (https://aistudio.google.com/docs/whats-new-gemini-4-argon.md). Gemini 3.6 documentation deprecates `temperature`, `top_p` and `top_k`, warns they will return 400 in future generations, and forbids prefilled model turns (https://aistudio.google.com/docs/whats-new-gemini-3.6).

Function calling offers `auto`, `any`, `none` and `validated` tool-choice modes and an `allowed_tools` filter; accuracy "declines as the number of candidates grows", and every declaration is billed as input on every request (https://aistudio.google.com/docs/function-calling.md). On `generateContent`, only the current turn's signatures are validated (https://aistudio.google.com/docs/thought-signatures.md?generate-content=true). <INFERENCE from="https://aistudio.google.com/docs/thought-signatures.md?generate-content=true">Masking or summarising completed earlier turns should not trigger signature errors, provided the current turn's model steps stay byte-identical.</INFERENCE>

The managed Antigravity agent uses "the same harness as the Antigravity IDE", defaults to Gemini 4 Hydrogen, runs only in Google-hosted sandboxes and compacts context at about 135k tokens (https://aistudio.google.com/docs/antigravity-agent.md).

### Google's own harness choices (Gemini CLI source, commit eecccfc)

Loop detection fires on 5 identical consecutive tool calls, on a 50-character chunk repeated 10 times, and, from turn 30, on an LLM check run every 5–15 turns that acts only at 0.9 confidence (https://github.com/google-gemini/gemini-cli/blob/main/packages/core/src/services/loopDetectionService.ts). A next-speaker check returns control to the model when its last message announced a next action or was cut off (https://github.com/google-gemini/gemini-cli/blob/main/packages/core/src/utils/nextSpeakerChecker.ts). Compression triggers at 50% of the window, keeps the latest 30% verbatim and writes an XML `state_snapshot` (https://github.com/google-gemini/gemini-cli/blob/main/packages/core/src/context/chatCompressionService.ts). Failed edits go to a fast-model fixer that corrects only the search string (https://github.com/google-gemini/gemini-cli/blob/main/packages/core/src/utils/llm-edit-fixer.ts). The system prompt says unnecessary turns cost more than other wasted context, wraps tool output in `<untrusted_context>` and ranks project over extension over global instructions (https://github.com/google-gemini/gemini-cli/blob/main/packages/core/src/prompts/snippets.ts). Output above 40,000 characters is truncated (https://github.com/google-gemini/gemini-cli/blob/main/packages/core/src/config/config.ts).

### Google design and CLI conventions

AIP-193 requires an `ErrorInfo` with an UPPER_SNAKE_CASE reason of at most 63 characters, a unique domain and metadata mirroring every value in the message, and asks for messages that are "brief but actionable" (https://google.aip.dev/193). `gcloud --format` uses `NAME[ATTRIBUTES](PROJECTION)` across json, yaml, table, csv, value and other formats (https://docs.cloud.google.com/sdk/gcloud/reference/topic/formats). Google's style guide uses sentence case for headings, labels and list items (https://developers.google.com/style/capitalization). Google Sans Code is an open fixed-width family made for Gemini and Android Studio (https://github.com/googlefonts/googlesans-code). Material Color Utilities assigns surface 98/6, onSurface 10/90, onSurfaceVariant 30/80, outline 50/60, outlineVariant 80/30 and error 40/80 in light/dark (https://github.com/material-foundation/material-color-utilities).

### Top Terminal-Bench techniques

Terminus-KIRA scores 74.8% with Gemini 3.1 Pro, 75.7% with Opus 4.6 and 75.5% with Codex 5.3, using native tool calls, image reading, a 30 KB output cap, `__CMDEND__<seq>` marker polling, summarise-and-retry on overflow and a double-confirmed completion checklist that re-reads the original instruction; it publishes no per-technique ablation (https://github.com/krafton-ai/KIRA). Meta-Harness found a 15-second, roughly 80-line environment bootstrap to be its best change, saw prompt and completion-flow edits regress by up to 6.7 points, and searched and evaluated on the same 89 tasks (https://arxiv.org/html/2603.28052v1).

## Evidence Table

| Claim | Primary Source | Publication Date | Evidence Type | URL |
|---|---|---|---|---|
| Interactions API is the default | Gemini API docs index | undated | Vendor documentation | https://aistudio.google.com/docs/llms.txt |
| Argon thinking levels, limits, pricing, caching | Gemini 4 Argon what's new | undated | Vendor documentation | https://aistudio.google.com/docs/whats-new-gemini-4-argon.md |
| Sampling deprecated, prefill forbidden | Gemini 3.6 what's new | undated | Vendor documentation | https://aistudio.google.com/docs/whats-new-gemini-3.6 |
| Built-in + custom tools combine; tool retrieval | Function calling | undated | Vendor documentation | https://aistudio.google.com/docs/function-calling.md |
| Thought-signature rules | Thought signatures (generateContent) | undated | Vendor documentation | https://aistudio.google.com/docs/thought-signatures.md?generate-content=true |
| Managed Antigravity agent | Antigravity agent | undated | Vendor documentation | https://aistudio.google.com/docs/antigravity-agent.md |
| Gemini CLI loop, speaker, compression, fixer, prompt, truncation | gemini-cli source | commit 2026-11-20 | Source code | https://github.com/google-gemini/gemini-cli/blob/main/packages/core/src/services/loopDetectionService.ts |
| KIRA techniques and scores | KIRA README | undated | Maintainer documentation | https://github.com/krafton-ai/KIRA |
| Meta-Harness discoveries | Lee et al. | v1 | Preprint | https://arxiv.org/html/2603.28052v1 |
| Error model | AIP-193 | undated | Standard | https://google.aip.dev/193 |
| gcloud formats | gcloud topic formats | undated | Vendor documentation | https://docs.cloud.google.com/sdk/gcloud/reference/topic/formats |

## Knowledge Gaps

- Community experience of `agy` and Gemini 4 harnesses was searched for nothing in this run (task t4); the owner's own measurements stand in.
- Material 3's site renders client-side and returned only its title, so role tones come from Material Color Utilities' source rather than the design site.
- No dedicated error-message page exists in Google's developer documentation style guide; AIP-193 is the closest Google rule set.
- NexAU-AHE, Droid, Warp and Codex CLI Terminal-Bench technique write-ups were not read.

## Recommended Next Steps

1. Measure stateless versus stateful Interactions on the owner's tasks, because state location decides whether a harness can mask and compact history itself.
2. Re-measure Gemini CLI's next-speaker check and loop thresholds on Gemini 4 before adopting them as defaults.
3. Run a KIRA-style completion checklist as an ablation, given Meta-Harness's evidence that completion-flow edits are high-risk.

## Addendum, 23 Nov 2026: Gemini 4 prices and the xhigh finding

Per 1M tokens (input / output incl. thinking / cached input), default thinking level, from each model's what's-new page:
- Gemini 4 Argon: $2 / $10 / $0.10 introductory, $4 / $20 / $0.20 from 1 Dec 2026; default `medium`. (https://aistudio.google.com/docs/whats-new-gemini-4-argon.md)
- Gemini 4 Carbon: $2 / $10 / $0.10 introductory, $4 / $20 / $0.20 from 1 Dec 2026; default `medium`. (https://aistudio.google.com/docs/whats-new-gemini-4-carbon.md)
- Gemini 4 Neon: $3 / $15 / $0.15; default `high`. (https://aistudio.google.com/docs/whats-new-gemini-4-neon.md)
- Gemini 4 Hydrogen: $1.50 / $7.50 / $0.075; default `high`. (https://aistudio.google.com/docs/whats-new-gemini-4-hydrogen.md)

The Flash helper-model price was not fetched (GEM-4 open). On the public Interactions/generateContent API, Gemini 4 Argon exposes only `low`/`medium`/`high` thinking; `xhigh` is reachable only on the Cloud Code subscription path as the integer 100 (Perch envelope read, perch-agy-auth.md P7).

## Addendum 2, 23 Nov 2026: the Gemini API CLI and Deep Research

### R§Gemini API CLI (https://aistudio.google.com/docs/cli.md)
The `gemini-api` binary is "a stateless, zero-dependency command-line client built for AI agents with shell access, scripts, and CI pipelines", distinct from the interactive `@google/gemini-cli`. It runs on the Interactions API. Commands and capabilities:
- `generate` (text, streams to stdout), `image` (generate/edit, writes a JPEG and prints the path), `tts` (24 kHz mono WAV, one or two speakers), `music` (Lyria), `video` (generate/edit MP4, `--async` returns an id), `analyze` (PDF, image, audio, video, CSV/text, YouTube URL), `transcribe` (speaker-labelled timestamped, `md|text|json|srt`).
- `agent` (`run`, `status`, `cancel`, `delete-interaction`, `create`, `list`, `get`, `delete`), `environments`, `credentials`, `webhooks`, `triggers`, `files`, `models`, `configure`, `auth`, `whoami`, `explore`.
Auth: `GEMINI_API_KEY` env var, or `gemini-api configure --api-key` (OS keychain; `--no-keyring` writes `~/.config/gemini-api/config.yaml`); verify with `whoami`. Output: streams by default; `-o json`, `-o toon`, `--jq`; streaming commands need `--stream=false` with `-o json`. There is NO documented command for quota, credits or rate limits; the usage dashboard is `https://aistudio.google.com/usage`; API keys at `https://aistudio.google.com/apikey`; billing setup `/docs/billing#setup-billing`; a non-AI-Studio project may need `/docs/verification` before the free tier works. Repo: github.com/google-gemini/gemini-api-cli.

### R§Deep Research (https://aistudio.google.com/docs/deep-research.md)
Deep Research "is an agent, not just a model" and "is exclusively available using the Interactions API", not generateContent. Agent ids: `deep-research-preview-04-2026` (standard, speed) and `deep-research-max-preview-04-2026` (max). Created via `client.interactions.create(input, agent, background=True)` or `POST /v1beta/interactions` with `Api-Revision: 2026-05-20`; `agent_config` sets `type: "deep-research"`, `thinking_summaries`, `visualization`, `collaborative_planning`. Tools `google_search`, `url_context`, `code_execution` are default-on; `mcp_server` and `file_search` available. Inputs: text, images, PDFs (uri + mime_type). "Agents are required to use background=True"; "can take several minutes" and exceeds synchronous timeouts; supports streaming with reconnection. CLI: `gemini-api agent run "<prompt>" --agent deep-research-preview-04-2026 --background --stream=false --jq '.id'`, then `agent status`. No pricing/quota stated on the page; preview.

## Addendum 3, 23 Nov 2026: Google AI plan credits for the Gemini API

Google AI Pro and Ultra subscriptions include monthly Google Cloud (GenAI) credits spendable on the Gemini API via AI Studio. This funds Deep Research and the other API tools.
- Amounts (secondary sources; confirm on the owner's own plan): Google AI Plus — none; Google AI Pro — $10/month; Google AI Ultra — $40 or $100/month by variant. (nocode.mba/articles/gemini-pricing; smartscope.blog; enjoy.dev/blog/google-ai-pro-ultra-api-credits)
- Official confirmation of the mechanism: Google built Google Developer Program Cloud credits into AI Studio so Pro/Ultra subscribers can set up billing, claim monthly credits and use the Gemini API without leaving AI Studio; live 13 Nov 2026. (blog.google/innovation-and-ai/technology/developers-tools/google-cloud-credits-gdp-ai-studio/)
- Caveats: the subscription does NOT include an API key — the user creates one and sets up billing; a $5 minimum prepay is still required even with promo credits; credits are per primary subscriber (not shared with family); each monthly grant is valid 12 months, grants stack, and AI Studio spends the earliest-expiring first.
- Two distinct perks: higher daily quotas inside AI Studio (work on sign-in) and the monthly Cloud credits for API usage (need the billing/claim steps). (the search summary; gotburnout.io; askwatch.app)
- Balance: managed in the AI Studio Billing tab (https://aistudio.google.com/billing) and usage at https://aistudio.google.com/usage; the billing page says balance management "must be done directly within the Google AI Studio Billing tab", so a programmatic dollar-balance read is not documented — likely dashboard-only (open: CRD-1). ($300 Cloud welcome credit cannot pay for Gemini API; prepay is deducted in near real-time. aistudio.google.com/docs/billing)
