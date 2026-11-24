package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/lprhodes/gravity/internal/gemapi"
	"github.com/lprhodes/gravity/internal/outcome"
)

// The Gemini API commands (GAPI-1..5). Deep Research runs through the
// Interactions API as a background job; the long-tail media tools shell out to
// the gemini-api CLI with the active account's credential injected. Each needs an
// api-key account with billing (AUTH-16); without one, the command fails with a
// structured, actionable error (ERR-5), never an opaque failure.

// mediaTools are the commands that shell out to the gemini-api CLI (GAPI-1).
var mediaCommands = map[string]bool{"tts": true, "music": true, "video": true, "transcribe": true}

// cmdResearch runs Gemini Deep Research (GAPI-3): gty research "<question>"
// [--max]. It creates the interaction, streams its status, and prints the cited
// report. The run needs an api-key with billing; without one it fails fast.
func cmdResearch(positionals []string, flags map[string]string, max bool, w io.Writer) int {
	question := strings.TrimSpace(strings.Join(positionals, " "))
	if question == "" {
		fmt.Fprintln(os.Stderr, `gty research: needs a question, e.g. gty research "what changed in Go 1.26"`)
		return outcome.ExitUsage
	}
	apiKey := resolveAPIKey()
	if apiKey == "" {
		fmt.Fprintln(os.Stderr, "gty: Deep Research needs an api-key account with billing (AUTH-16): run gty auth login and select an api-key account, or set GEMINI_API_KEY; see gty usage --explain")
		return outcome.ExitError
	}
	runner := &gemapi.ResearchRunner{
		APIKey: apiKey,
		OnStatus: func(s gemapi.InteractionStatus) {
			fmt.Fprintf(w, "research %s…\n", gemapi.SafeStatus(s))
		},
	}
	// A long job, left and returned to (§11): bounded only by the overall context.
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	rep, err := runner.Run(ctx, question, max)
	if err != nil {
		fmt.Fprintln(os.Stderr, "gty:", err)
		return outcome.ExitError
	}
	if rep.Status == gemapi.StatusFailed {
		fmt.Fprintln(os.Stderr, "gty: the research run failed:", rep.Error)
		return outcome.ExitError
	}
	fmt.Fprintln(w, rep.Text)
	if len(rep.Citations) > 0 {
		fmt.Fprintln(w, "\nSources:")
		for i, c := range rep.Citations {
			fmt.Fprintf(w, "  [%d] %s — %s\n", i+1, c.Title, c.URI)
		}
	}
	return outcome.ExitDone
}

// cmdMedia runs a long-tail media tool through the gemini-api CLI (GAPI-1/1a):
// the CLI is spawned with the active account's credential injected and its
// stored auth scrubbed. Without the CLI or a key it fails with a structured
// error, never an install prompt.
func cmdMedia(tool string, args []string, w io.Writer) int {
	apiKey := resolveAPIKey()
	bin, _ := gemapi.CLIAvailable(os.Getenv("GEMINI_API_BIN"))
	cmd, err := gemapi.SpawnMedia(bin, tool, apiKey, args)
	if err != nil {
		fmt.Fprintln(os.Stderr, "gty:", err)
		return outcome.ExitError
	}
	// Generated media is written under the session directory (GAPI-5); the CLI
	// writes the file and prints its path, which Gravity passes through.
	cmd.Stdout = w
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "gty: the media tool failed:", err)
		return outcome.ExitError
	}
	return outcome.ExitDone
}
