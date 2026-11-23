package tools

// Gemini function declarations for the core tools (TOOL-2). The model can only
// call a tool it has been declared, so the request carries these schemas. They
// match the arguments the runtime executor reads, and are byte-identical across
// turns (PROMPT-3) because they are built from this static table. delegate is
// excluded: it is off by default and the loop, not the model-facing surface,
// owns it.

// Schema is the OpenAPI subset Gemini accepts for a parameter.
type Schema struct {
	Type        string            `json:"type"`
	Description string            `json:"description,omitempty"`
	Properties  map[string]Schema `json:"properties,omitempty"`
	Items       *Schema           `json:"items,omitempty"`
	Required    []string          `json:"required,omitempty"`
}

// FunctionDeclaration is one tool as Gemini's API declares it.
type FunctionDeclaration struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Parameters  Schema `json:"parameters"`
}

func str(desc string) Schema   { return Schema{Type: "string", Description: desc} }
func boolS(desc string) Schema { return Schema{Type: "boolean", Description: desc} }
func numS(desc string) Schema  { return Schema{Type: "number", Description: desc} }

// FunctionDeclarations returns the declarations for the core tools (excluding
// delegate). The schemas mirror internal/runtime's executor argument reads.
func FunctionDeclarations() []FunctionDeclaration {
	obj := func(props map[string]Schema, required ...string) Schema {
		return Schema{Type: "object", Properties: props, Required: required}
	}
	return []FunctionDeclaration{
		{"view_file", "Read a file's contents", obj(map[string]Schema{
			"path": str("workspace-relative path to the file"),
		}, "path")},
		{"view_file_outline", "List a file's top-level symbols with line numbers", obj(map[string]Schema{
			"path": str("workspace-relative path to the file"),
		}, "path")},
		{"grep_search", "Regex-search file contents across the workspace", obj(map[string]Schema{
			"query": str("a regular expression"),
			"path":  str("optional subdirectory to search; defaults to the whole workspace"),
		}, "query")},
		{"find_by_name", "Find files whose name matches a glob", obj(map[string]Schema{
			"pattern": str("a filename glob, e.g. *.go"),
		}, "pattern")},
		{"list_dir", "List a directory's entries", obj(map[string]Schema{
			"path": str("workspace-relative directory; defaults to the workspace root"),
		})},
		{"edit", "Replace exact text in a file already read", obj(map[string]Schema{
			"path": str("workspace-relative path to the file"),
			"edits": {Type: "array", Description: "the replacements to apply in order", Items: &Schema{
				Type: "object",
				Properties: map[string]Schema{
					"target":         str("the exact text to replace"),
					"replacement":    str("the replacement text"),
					"allow_multiple": boolS("replace every occurrence rather than requiring a unique match"),
				},
				Required: []string{"target", "replacement"},
			}},
		}, "path", "edits")},
		{"write_to_file", "Create a file, or replace one already read", obj(map[string]Schema{
			"path":    str("workspace-relative path to the file"),
			"content": str("the full file contents"),
		}, "path", "content")},
		{"run_command", "Run a shell command", obj(map[string]Schema{
			"command":    str("the command line to run"),
			"background": boolS("run in the background and return a job id"),
			"cwd":        str("working directory for the command"),
			"ready_port": numS("for a background server, the TCP port that signals readiness"),
		}, "command")},
		{"command_status", "Read a background command's new output and exit status", obj(map[string]Schema{
			"job_id":       str("the id returned by a background run_command"),
			"wait_seconds": numS("wait up to this many seconds for output or exit"),
		}, "job_id")},
		{"update_plan", "Set the current plan (todo list)", obj(map[string]Schema{
			"items": {Type: "array", Description: "the plan items", Items: &Schema{
				Type: "object",
				Properties: map[string]Schema{
					"id":     str("a stable id for the item"),
					"text":   str("what the item is"),
					"status": str("pending, in_progress, done or blocked"),
				},
				Required: []string{"id", "text"},
			}},
		}, "items")},
		{"update_topic", "Report the current phase to the user", obj(map[string]Schema{
			"title":   str("a short phase title"),
			"summary": str("one line on what this phase is doing"),
		}, "title")},
	}
}

// Gemini built-in tools (TOOL-3). google_search and url_context are declared in
// the same tools array as the function declarations, each as its own block; the
// model combines them with the custom functions. code_execution is a third
// built-in but is off by default (GEM-6) and not returned here. These give the
// model real web search and URL reading, which a coding agent needs for current
// library docs.

// WebSearchToolBlocks returns the always-on built-in tool blocks (TOOL-3): one
// {"google_search": {}} and one {"url_context": {}}. Each is a map so it
// serialises as the API's built-in-tool shape rather than a functionDeclarations
// block.
func WebSearchToolBlocks() []map[string]any {
	return []map[string]any{
		{"google_search": map[string]any{}},
		{"url_context": map[string]any{}},
	}
}
