VERDICT: C
CONFIDENCE: medium

### Ranking
C — native where the value and the SDK coverage both are (E2, E5), and the CLI is optional, so a missing second binary never breaks the core product.
A — keeps every constraint cleanly (E1, §8.6), but makes one developer track Google's media endpoints for rarely used tools (E5, E6).
B — least code, but puts deep research and analyze, the two tools that matter, behind a required second binary, a second process and reconciled auth (E7).

### Why
Deep research and analyze are the tools a coding agent actually uses (E5), and the Go SDK already exposes both, including `client.Interactions` (E2), so native costs little there and keeps accounts and credit accounting in one place (§8.6). The maintenance argument for shelling out (E6, E3) is strongest for tts, music, video and transcribe, where API churn is likely and usage is low (E5). Making the CLI optional rather than required keeps the single-binary promise (E1): a media tool call spawns a process only on demand, so one-process-at-idle (PERF-3) holds. The agy precedent (E4) is weaker than it looks, because Gravity reads that binary for version and credentials rather than running it as a tool backend, so B is a new kind of dependency. The unresolved risk in C is §8.6: a CLI call authenticated by its own stored credentials would spend credits Gravity cannot see.

### Interactive vs headless / default vs opt-in
Native tools are on by default in both modes; CLI-backed media tools register only when the binary is detected, and Gravity passes its active account's credential into the subprocess rather than letting the CLI use its own. In headless mode a missing CLI should fail the tool call with a clear error and no install prompt, and a config key should let the owner disable the CLI-backed tools entirely.

### What would change my mind
If the gemini-api CLI cannot accept an injected credential or report usage per call, credit accounting breaks for the media tools and I would move to A for whichever of them the SDK covers, dropping the rest. If the Interactions surface in the Go SDK turns out to be unstable or incomplete for Deep Research, B becomes reasonable for that one tool.

### Better option (only if one exists)
A refinement of C rather than a new option: draw the line at "what the SDK already ships as a thin call", so image and files go native alongside deep research and analyze (E2), and only tts, music, video and transcribe go to the CLI. Put every tool behind one Go interface, so that moving a tool between native and CLI later changes one implementation and nothing else.
