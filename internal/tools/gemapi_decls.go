package tools

// GemAPIDeclarations returns the model-callable Gemini API tool declarations
// (PRD §8.7, §9.0, GAPI-1/2). They are off by default (tools.gemini_api=false)
// and policy-gated because they spend credit on an api-key account. Long-tail
// media tools are included only when includeMedia is true (the gemini-api CLI
// is present or media tools were explicitly enabled).
func GemAPIDeclarations(includeMedia bool) []FunctionDeclaration {
	obj := func(props map[string]Schema, required ...string) Schema {
		return Schema{Type: "object", Properties: props, Required: required}
	}
	out := []FunctionDeclaration{
		{"gemini_research", "Run Gemini Deep Research on a question and return a cited report (spends API credit)", obj(map[string]Schema{
			"question": str("the research question"),
			"max":      boolS("use the deep-research-max agent"),
		}, "question")},
		{"gemini_generate", "Generate text with a Gemini API model (spends API credit)", obj(map[string]Schema{
			"prompt": str("the prompt to send"),
			"model":  str("optional model id; defaults to gemini-flash-latest"),
		}, "prompt")},
		{"gemini_analyze", "Analyze a workspace file (image, PDF, audio, video, CSV, text) with Gemini (spends API credit)", obj(map[string]Schema{
			"path":   str("workspace-relative path to the file"),
			"prompt": str("what to analyze or extract from the file"),
			"model":  str("optional model id; defaults to gemini-flash-latest"),
		}, "path", "prompt")},
		{"gemini_image", "Generate an image with Gemini and save it to the session media directory (spends API credit)", obj(map[string]Schema{
			"prompt": str("description of the image to generate"),
			"name":   str("optional output filename, e.g. diagram.png"),
			"model":  str("optional image model id"),
		}, "prompt")},
		{"gemini_files", "List or delete files uploaded to the Gemini Files API (spends API credit)", obj(map[string]Schema{
			"action": str("list or delete"),
			"name":   str("file resource name (for delete, e.g. files/abc123)"),
		}, "action")},
	}
	if includeMedia {
		out = append(out,
			FunctionDeclaration{"gemini_tts", "Synthesize speech via the gemini-api CLI (spends API credit)", obj(map[string]Schema{
				"args": {Type: "array", Description: "CLI arguments for gemini-api tts", Items: &Schema{Type: "string"}},
			}, "args")},
			FunctionDeclaration{"gemini_music", "Generate music via the gemini-api CLI (spends API credit)", obj(map[string]Schema{
				"args": {Type: "array", Description: "CLI arguments for gemini-api music", Items: &Schema{Type: "string"}},
			}, "args")},
			FunctionDeclaration{"gemini_video", "Generate video via the gemini-api CLI (spends API credit)", obj(map[string]Schema{
				"args": {Type: "array", Description: "CLI arguments for gemini-api video", Items: &Schema{Type: "string"}},
			}, "args")},
			FunctionDeclaration{"gemini_transcribe", "Transcribe audio via the gemini-api CLI (spends API credit)", obj(map[string]Schema{
				"args": {Type: "array", Description: "CLI arguments for gemini-api transcribe", Items: &Schema{Type: "string"}},
			}, "args")},
		)
	}
	return out
}
