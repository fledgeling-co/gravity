package runtime

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/fledgeling-co/gravity/internal/gemapi"
	"github.com/fledgeling-co/gravity/internal/workspace"
)

// runGemAPITool executes an agent-callable Gemini API tool (PRD §8.7, GAPI-2).
// Every call is already policy-gated as classCommand because it spends API
// credit; workspace files passed to gemini_analyze still obey WS-5 (inside the
// workspace) and WS-6 (never send a secret file's raw bytes off-box).
func (e *Executor) runGemAPITool(ctx context.Context, name string, args map[string]any) ToolResult {
	switch name {
	case "gemini_research":
		question := argString(args, "question")
		if question == "" {
			return errResult("gemini_research needs a question")
		}
		runner := &gemapi.ResearchRunner{APIKey: e.GemAPIKey}
		rep, err := runner.Run(ctx, question, argBool(args, "max"))
		if err != nil {
			if rep.ID != "" {
				return errResult("gemini_research failed (%v); interaction id: %s", err, rep.ID)
			}
			return errResult("gemini_research: %v", err)
		}
		if rep.Status == gemapi.StatusFailed {
			return errResult("gemini_research failed: %s", rep.Error)
		}
		var b strings.Builder
		b.WriteString(rep.Text)
		if len(rep.Citations) > 0 {
			b.WriteString("\n\nSources:\n")
			for i, c := range rep.Citations {
				fmt.Fprintf(&b, "  [%d] %s — %s\n", i+1, c.Title, c.URI)
			}
		}
		return ToolResult{Output: b.String()}

	case "gemini_generate":
		out, err := gemapi.Generate(ctx, nil, e.GemAPIKey, argString(args, "model"), argString(args, "prompt"))
		if err != nil {
			return errResult("gemini_generate: %v", err)
		}
		return ToolResult{Output: out}

	case "gemini_analyze":
		path := argString(args, "path")
		if path == "" {
			return errResult("gemini_analyze needs a workspace-relative path")
		}
		abs, err := e.WS.Resolve(path)
		if err != nil {
			return errResult("gemini_analyze: %v", err)
		}
		if workspace.IsSecretFile(filepath.Base(path)) || workspace.IsSecretFile(filepath.Base(abs)) {
			return errResult("gemini_analyze refuses secret-bearing file %q (WS-6)", path)
		}
		fi, err := os.Stat(abs)
		if err != nil {
			return errResult("gemini_analyze: %v", err)
		}
		const maxAnalyzeBytes = 10 << 20
		if fi.Size() > maxAnalyzeBytes {
			return errResult("gemini_analyze: %s is %d bytes (limit %d bytes)", path, fi.Size(), maxAnalyzeBytes)
		}
		data, err := os.ReadFile(abs)
		if err != nil {
			return errResult("gemini_analyze: %v", err)
		}
		out, err := gemapi.Analyze(ctx, nil, e.GemAPIKey, argString(args, "model"), argString(args, "prompt"), filepath.Base(abs), data)
		if err != nil {
			return errResult("gemini_analyze: %v", err)
		}
		return ToolResult{Output: out}

	case "gemini_image":
		raw, mimeType, caption, err := gemapi.GenerateImage(ctx, nil, e.GemAPIKey, argString(args, "model"), argString(args, "prompt"))
		if err != nil {
			return errResult("gemini_image: %v", err)
		}
		outName := filepath.Base(strings.TrimSpace(argString(args, "name")))
		if outName == "" || outName == "." || outName == string(filepath.Separator) {
			ext := ".png"
			if strings.Contains(mimeType, "jpeg") {
				ext = ".jpg"
			} else if strings.Contains(mimeType, "webp") {
				ext = ".webp"
			}
			outName = "generated" + ext
		}
		sessDir := e.SessionDir
		if sessDir == "" {
			sessDir = filepath.Join(os.TempDir(), "gravity-media")
		}
		dst := gemapi.MediaOutputPath(sessDir, "image", outName)
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			return errResult("gemini_image: create output dir: %v", err)
		}
		if err := os.WriteFile(dst, raw, 0o600); err != nil {
			return errResult("gemini_image: write file: %v", err)
		}
		msg := fmt.Sprintf("wrote image (%s, %d bytes) to %s", mimeType, len(raw), dst)
		if caption != "" {
			msg += "\n" + caption
		}
		return ToolResult{Output: msg}

	case "gemini_files":
		switch strings.ToLower(argString(args, "action")) {
		case "list", "":
			files, err := gemapi.ListFiles(ctx, nil, e.GemAPIKey)
			if err != nil {
				return errResult("gemini_files: %v", err)
			}
			if len(files) == 0 {
				return ToolResult{Output: "no uploaded files"}
			}
			var b strings.Builder
			for _, f := range files {
				fmt.Fprintf(&b, "%s\t%s\t%s\t%s\n", f.Name, f.MimeType, f.State, f.DisplayName)
			}
			return ToolResult{Output: strings.TrimRight(b.String(), "\n")}
		case "delete":
			if err := gemapi.DeleteFile(ctx, nil, e.GemAPIKey, argString(args, "name")); err != nil {
				return errResult("gemini_files delete: %v", err)
			}
			return ToolResult{Output: "deleted " + argString(args, "name")}
		default:
			return errResult("gemini_files: unknown action %q (use list or delete)", argString(args, "action"))
		}

	case "gemini_tts", "gemini_music", "gemini_video", "gemini_transcribe":
		tool := strings.TrimPrefix(name, "gemini_")
		bin, _ := gemapi.CLIAvailable(e.GemAPIBin)
		var cliArgs []string
		if rawArgs, ok := args["args"].([]any); ok {
			for _, a := range rawArgs {
				if s, ok := a.(string); ok {
					cliArgs = append(cliArgs, s)
				}
			}
		}
		cmd, err := gemapi.SpawnMedia(bin, tool, e.GemAPIKey, cliArgs)
		if err != nil {
			return errResult("%v", err)
		}
		out, err := cmd.CombinedOutput()
		if err != nil {
			return errResult("gemini_%s failed: %v\n%s", tool, err, string(out))
		}
		return ToolResult{Output: string(out)}
	}
	return errResult("unknown gemini tool %q", name)
}
