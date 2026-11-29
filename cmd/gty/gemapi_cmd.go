package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/fledgeling-co/gravity/internal/account"
	"github.com/fledgeling-co/gravity/internal/gemapi"
	"github.com/fledgeling-co/gravity/internal/outcome"
)

// The Gemini API commands (GAPI-1..5). Deep Research runs through the
// Interactions API as a background job; the long-tail media tools shell out to
// the gemini-api CLI with the active account's credential injected. Each needs an
// api-key account with billing (AUTH-16); without one, the command fails with a
// structured, actionable error (ERR-5), never an opaque failure.

// cmdResearch runs Gemini Deep Research (GAPI-3):
//
//	gty research "<question>" [--max] [--timeout=90m]
//	gty research --status=<id>
//	gty research --resume=<id> [--timeout=90m]
//
// It prints the interaction id immediately upon creation (before any polling),
// defaults to a 90-minute timeout so 36–70 minute Max runs do not abort early,
// and prints resume/status instructions carrying the interaction id if the run
// times out or is interrupted.
func cmdResearch(positionals []string, flags map[string]string, max bool, w io.Writer) int {
	if !gemapiZDRAllowed(zdrOnlyEnabled(), os.Stderr) {
		return outcome.ExitError
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return runResearchCmd(ctx, positionals, flags, max, w, os.Stderr, 0)
}

// gemapiZDRAllowed enforces MODEL-14 fail-closed for the Gemini API commands:
// they call the Gemini Developer API on an api-key credential, which offers no
// Zero Data Retention guarantee, so with ZDR on they refuse with
// ZDR_UNAVAILABLE before any prompt or file leaves the machine.
func gemapiZDRAllowed(zdr bool, errW io.Writer) bool {
	if err := checkZDRForBackend(zdr, "", account.APIKey, "", false); err != nil {
		fmt.Fprintln(errW, "gty:", err)
		return false
	}
	return true
}

// signalContext is a context cancelled by SIGINT/SIGTERM, for the CLI entry
// points of the Gemini API commands.
func signalContext() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
}

func runResearchCmd(parent context.Context, positionals []string, flags map[string]string, max bool, w, errW io.Writer, pollInterval time.Duration) int {
	statusID := strings.TrimSpace(flags["status"])
	resumeID := strings.TrimSpace(flags["resume"])
	question := strings.TrimSpace(strings.Join(positionals, " "))
	if statusID == "" && resumeID == "" && question == "" {
		fmt.Fprintln(errW, `gty research: needs a question (or --status=<id> / --resume=<id>), e.g. gty research "what changed in Go 1.26"`)
		return outcome.ExitUsage
	}
	timeout := gemapi.DefaultResearchTimeout
	if raw := strings.TrimSpace(flags["timeout"]); raw != "" {
		d, err := time.ParseDuration(raw)
		if err != nil || d <= 0 {
			fmt.Fprintf(errW, "gty research: invalid --timeout %q (use a Go duration like 90m or 2h)\n", raw)
			return outcome.ExitUsage
		}
		timeout = d
	}
	apiKey := resolveAPIKey()
	if apiKey == "" {
		fmt.Fprintln(errW, "gty: Deep Research needs an api-key account with billing (AUTH-16): run gty auth login and select an api-key account, or set GEMINI_API_KEY; see gty usage --explain")
		return outcome.ExitError
	}
	runner := &gemapi.ResearchRunner{
		APIKey:   apiKey,
		Interval: pollInterval,
		Timeout:  timeout,
		OnCreated: func(id string) {
			fmt.Fprintf(w, "interaction id: %s\n", id)
		},
		OnStatus: func(s gemapi.InteractionStatus) {
			fmt.Fprintf(w, "research %s…\n", gemapi.SafeStatus(s))
		},
	}

	if statusID != "" {
		ctx, cancel := context.WithTimeout(parent, 2*time.Minute)
		defer cancel()
		rep, err := runner.Status(ctx, statusID)
		if err != nil {
			fmt.Fprintln(errW, "gty:", err)
			return outcome.ExitError
		}
		return printResearchReport(rep, w, errW)
	}

	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	var (
		rep gemapi.ResearchReport
		err error
	)
	if resumeID != "" {
		fmt.Fprintf(w, "resuming interaction id: %s\n", gemapi.SafeID(resumeID))
		rep, err = runner.Resume(ctx, resumeID)
	} else {
		rep, err = runner.Run(ctx, question, max)
	}
	if err != nil {
		if rep.ID != "" {
			fmt.Fprintf(errW, "gty: research run did not finish (%v); interaction id: %s\n", err, rep.ID)
			fmt.Fprintf(errW, "check status with: gty research --status=%s  (or: gemini-api agent status %s)\n", rep.ID, rep.ID)
			fmt.Fprintf(errW, "resume polling with: gty research --resume=%s\n", rep.ID)
		} else {
			fmt.Fprintln(errW, "gty:", err)
		}
		if parent.Err() != nil {
			return outcome.ExitInterrupted
		}
		return outcome.ExitError
	}
	return printResearchReport(rep, w, errW)
}

func printResearchReport(rep gemapi.ResearchReport, w, errW io.Writer) int {
	if rep.Status == gemapi.StatusFailed {
		fmt.Fprintln(errW, "gty: the research run failed:", rep.Error)
		return outcome.ExitError
	}
	if !rep.Status.Terminal() {
		fmt.Fprintf(w, "interaction %s: %s\n", rep.ID, gemapi.SafeStatus(rep.Status))
		return outcome.ExitDone
	}
	if rep.Status == gemapi.StatusCancelled {
		fmt.Fprintf(errW, "gty: the research run %s was cancelled\n", rep.ID)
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
	if !gemapiZDRAllowed(zdrOnlyEnabled(), os.Stderr) {
		return outcome.ExitError
	}
	ctx, stop := signalContext()
	defer stop()
	return runMediaCmd(ctx, tool, args, w, os.Stderr)
}

func runMediaCmd(ctx context.Context, tool string, args []string, w, errW io.Writer) int {
	apiKey := resolveAPIKey()
	bin, _ := gemapi.CLIAvailable(os.Getenv("GEMINI_API_BIN"))
	cmd, err := gemapi.SpawnMediaContext(ctx, bin, tool, apiKey, args)
	if err != nil {
		fmt.Fprintln(errW, "gty:", err)
		return outcome.ExitError
	}
	// Generated media is written under the session directory (GAPI-5); the CLI
	// writes the file and prints its path, which Gravity passes through.
	cmd.Stdout = w
	cmd.Stderr = errW
	if err := cmd.Run(); err != nil {
		fmt.Fprintln(errW, "gty: the media tool failed:", err)
		return outcome.ExitError
	}
	return outcome.ExitDone
}

// cmdAnalyze analyzes a local file (PDF, image, audio, video, CSV, text) via
// the Gemini API (GAPI-1).
func cmdAnalyze(positionals []string, flags map[string]string, w io.Writer) int {
	if !gemapiZDRAllowed(zdrOnlyEnabled(), os.Stderr) {
		return outcome.ExitError
	}
	ctx, stop := signalContext()
	defer stop()
	return runAnalyzeCmd(ctx, positionals, flags, w, os.Stderr)
}

func runAnalyzeCmd(parent context.Context, positionals []string, flags map[string]string, w, errW io.Writer) int {
	if len(positionals) == 0 {
		fmt.Fprintln(errW, `gty analyze: needs a file path, e.g. gty analyze diagram.png "describe the architecture"`)
		return outcome.ExitUsage
	}
	path := positionals[0]
	prompt := strings.TrimSpace(strings.Join(positionals[1:], " "))
	data, err := os.ReadFile(path)
	if err != nil {
		fmt.Fprintln(errW, "gty analyze:", err)
		return outcome.ExitError
	}
	ctx, cancel := context.WithTimeout(parent, 5*time.Minute)
	defer cancel()
	out, err := gemapi.Analyze(ctx, nil, resolveAPIKey(), flags["model"], prompt, path, data)
	if err != nil {
		fmt.Fprintln(errW, "gty:", err)
		return outcome.ExitError
	}
	fmt.Fprintln(w, out)
	return outcome.ExitDone
}

// cmdImage generates an image via Gemini and writes it to --out or the session
// media directory (GAPI-1, GAPI-5).
func cmdImage(positionals []string, flags map[string]string, w io.Writer) int {
	if !gemapiZDRAllowed(zdrOnlyEnabled(), os.Stderr) {
		return outcome.ExitError
	}
	ctx, stop := signalContext()
	defer stop()
	return runImageCmd(ctx, positionals, flags, w, os.Stderr)
}

func runImageCmd(parent context.Context, positionals []string, flags map[string]string, w, errW io.Writer) int {
	prompt := strings.TrimSpace(strings.Join(positionals, " "))
	if prompt == "" {
		fmt.Fprintln(errW, `gty image: needs a prompt, e.g. gty image "minimalist dark blueprint"`)
		return outcome.ExitUsage
	}
	ctx, cancel := context.WithTimeout(parent, 5*time.Minute)
	defer cancel()
	raw, mimeType, caption, err := gemapi.GenerateImage(ctx, nil, resolveAPIKey(), flags["model"], prompt)
	if err != nil {
		fmt.Fprintln(errW, "gty:", err)
		return outcome.ExitError
	}
	dst := strings.TrimSpace(flags["out"])
	if dst == "" {
		ext := ".png"
		if strings.Contains(mimeType, "jpeg") {
			ext = ".jpg"
		} else if strings.Contains(mimeType, "webp") {
			ext = ".webp"
		}
		// CWE-377: an unpredictable, exclusively-created (O_EXCL, 0600) file in a
		// private 0700 directory, never a guessable timestamp path in shared /tmp.
		path, werr := writeExclusiveTemp("gravity-image-*", "image-*"+ext, raw)
		if werr != nil {
			fmt.Fprintln(errW, "gty image:", werr)
			return outcome.ExitError
		}
		dst = path
	} else {
		if err := os.MkdirAll(dstDir(dst), 0o700); err != nil {
			fmt.Fprintln(errW, "gty image:", err)
			return outcome.ExitError
		}
		if err := os.WriteFile(dst, raw, 0o600); err != nil {
			fmt.Fprintln(errW, "gty image:", err)
			return outcome.ExitError
		}
	}
	fmt.Fprintf(w, "%s (%s, %d bytes)\n", dst, mimeType, len(raw))
	if caption != "" {
		fmt.Fprintln(w, caption)
	}
	return outcome.ExitDone
}

// writeExclusiveTemp writes data to a new file named by filePattern inside a
// fresh private directory (os.MkdirTemp, 0700) under os.TempDir(), created with
// O_CREATE|O_EXCL at 0600 (os.CreateTemp), so no other local user can
// pre-create or symlink the path, and concurrent runs never collide.
func writeExclusiveTemp(dirPattern, filePattern string, data []byte) (string, error) {
	dir, err := os.MkdirTemp("", dirPattern)
	if err != nil {
		return "", err
	}
	f, err := os.CreateTemp(dir, filePattern)
	if err != nil {
		_ = os.RemoveAll(dir)
		return "", err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.RemoveAll(dir)
		return "", err
	}
	if err := f.Close(); err != nil {
		_ = os.RemoveAll(dir)
		return "", err
	}
	return f.Name(), nil
}

func dstDir(path string) string {
	i := strings.LastIndexByte(path, os.PathSeparator)
	if i <= 0 {
		return "."
	}
	return path[:i]
}

// cmdFiles lists or deletes files uploaded to the Gemini Files API (GAPI-1).
func cmdFiles(command string, positionals []string, w io.Writer) int {
	if !gemapiZDRAllowed(zdrOnlyEnabled(), os.Stderr) {
		return outcome.ExitError
	}
	ctx, stop := signalContext()
	defer stop()
	return runFilesCmd(ctx, command, positionals, w, os.Stderr)
}

func runFilesCmd(parent context.Context, command string, positionals []string, w, errW io.Writer) int {
	ctx, cancel := context.WithTimeout(parent, 2*time.Minute)
	defer cancel()
	switch command {
	case "list", "":
		files, err := gemapi.ListFiles(ctx, nil, resolveAPIKey())
		if err != nil {
			fmt.Fprintln(errW, "gty:", err)
			return outcome.ExitError
		}
		if len(files) == 0 {
			fmt.Fprintln(w, "no uploaded files")
			return outcome.ExitDone
		}
		for _, f := range files {
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", f.Name, f.MimeType, f.State, f.DisplayName)
		}
		return outcome.ExitDone
	case "delete":
		if len(positionals) == 0 {
			fmt.Fprintln(errW, "gty files delete: needs a file name (e.g. files/abc123)")
			return outcome.ExitUsage
		}
		if err := gemapi.DeleteFile(ctx, nil, resolveAPIKey(), positionals[0]); err != nil {
			fmt.Fprintln(errW, "gty:", err)
			return outcome.ExitError
		}
		fmt.Fprintf(w, "deleted %s\n", positionals[0])
		return outcome.ExitDone
	default:
		fmt.Fprintf(errW, "gty files: unknown subcommand %q (use list or delete)\n", command)
		return outcome.ExitUsage
	}
}

// cmdAgent manages Interactions API managed-agent resources (GAPI-4):
// `gty agent run|status|cancel|list|get|delete ...`
func cmdAgent(command string, positionals []string, flags map[string]string, w io.Writer) int {
	if command != "" && !gemapiZDRAllowed(zdrOnlyEnabled(), os.Stderr) {
		return outcome.ExitError
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	switch command {
	case "run":
		if len(positionals) == 0 {
			fmt.Fprintln(os.Stderr, `gty agent run: needs a prompt, e.g. gty agent run "research Go 1.26"`)
			return outcome.ExitUsage
		}
		sigCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		return runResearchCmd(sigCtx, positionals, flags, flags["tier"] == "max", w, os.Stderr, 0)
	case "status":
		if len(positionals) == 0 {
			fmt.Fprintln(os.Stderr, "gty agent status: needs an interaction id")
			return outcome.ExitUsage
		}
		return runResearchCmd(ctx, nil, map[string]string{"status": positionals[0]}, false, w, os.Stderr, 0)
	case "cancel":
		if len(positionals) == 0 {
			fmt.Fprintln(os.Stderr, "gty agent cancel: needs an interaction id")
			return outcome.ExitUsage
		}
		out, err := gemapi.CancelInteraction(ctx, nil, resolveAPIKey(), positionals[0])
		if err != nil {
			fmt.Fprintln(os.Stderr, "gty:", err)
			return outcome.ExitError
		}
		if strings.TrimSpace(out) != "" {
			fmt.Fprintln(w, out)
		} else {
			fmt.Fprintf(w, "cancelled %s\n", gemapi.SafeID(positionals[0]))
		}
		return outcome.ExitDone
	case "list", "get", "delete", "":
		resName := ""
		if len(positionals) > 0 {
			resName = positionals[0]
		}
		if resName == "" {
			fmt.Fprintln(w, "managed-agent resources: environments, credentials, webhooks, triggers")
			fmt.Fprintln(w, "usage: gty agent list <resource> | gty agent run <prompt> | gty agent status <id> | gty agent cancel <id>")
			return outcome.ExitDone
		}
		res := gemapi.AgentResource(resName)
		method, id := "GET", ""
		if command == "get" || command == "delete" {
			if len(positionals) < 2 {
				fmt.Fprintf(os.Stderr, "gty agent %s %s: needs a resource id\n", command, resName)
				return outcome.ExitUsage
			}
			id = positionals[1]
		}
		if command == "delete" {
			method = "DELETE"
		}
		out, err := gemapi.AgentCall(ctx, nil, resolveAPIKey(), method, res, id, flags["body"])
		if err != nil {
			fmt.Fprintln(os.Stderr, "gty:", err)
			return outcome.ExitError
		}
		fmt.Fprintln(w, out)
		return outcome.ExitDone
	default:
		fmt.Fprintf(os.Stderr, "gty agent: unknown subcommand %q (use run, status, cancel, list, get, or delete)\n", command)
		return outcome.ExitUsage
	}
}
