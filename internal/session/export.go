package session

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/fledgeling-co/gravity/internal/errs"
	"github.com/fledgeling-co/gravity/internal/redact"
	"github.com/fledgeling-co/gravity/internal/workspace"
)

// Portable session export (redacted Markdown and `.zip`) and zip-slip-hardened
// import (SESS-10, SEC-1, SEC-2).

// Hard security ceilings enforced on `.zip` session imports so decompression
// bombs or archive floods fail closed with SESSION_IMPORT_UNSAFE.
const (
	MaxImportEntries    = 512
	MaxImportFileBytes  = 32 << 20 // 32 MiB per entry
	MaxImportTotalBytes = 64 << 20 // 64 MiB total uncompressed
)

// ImportOptions configures ImportZip and ImportZipReader.
type ImportOptions struct {
	// TargetID optionally overrides the imported session ID instead of using meta.json's id.
	TargetID string
	// Redactor optionally supplies additional literal values to scrub on import.
	Redactor Redactor
	// MaxEntries, MaxFileBytes, MaxTotalBytes optionally tighten the import bounds
	// (values <= 0 or exceeding the hard package ceilings use the hard ceilings).
	MaxEntries    int
	MaxFileBytes  int64
	MaxTotalBytes int64
}

// ExportMarkdown writes a secret-redacted Markdown transcript of session id to w (SESS-10).
func ExportMarkdown(root, id string, w io.Writer, r Redactor) error {
	if err := validSessionID(id); err != nil {
		return err
	}
	sdir := filepath.Join(root, id)
	m, err := readMeta(sdir)
	if err != nil {
		return err
	}
	if m.Schema > SchemaVersion {
		return errs.New(errs.ReasonSchemaTooNew,
			fmt.Sprintf("session %s was written by schema %d; this build understands %d", id, m.Schema, SchemaVersion),
			map[string]string{"session": id, "found": fmt.Sprint(m.Schema), "supported": fmt.Sprint(SchemaVersion)})
	}
	red := layeredRedactor{extra: r}
	sum, evs, _, ok := inspectSessionDir(sdir, id, false)
	if !ok {
		return fmt.Errorf("session %q could not be read", id)
	}

	title := red.Redact(SanitizeWindowTitle(sum.Title))
	if title == "" {
		title = id
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n", title)
	fmt.Fprintf(&b, "- **Session ID:** `%s`\n", id)
	fmt.Fprintf(&b, "- **Schema:** v%d\n", SchemaVersion)
	if sum.WorkDir != "" {
		fmt.Fprintf(&b, "- **Workspace:** `%s`\n", red.Redact(SanitizePath(sum.WorkDir)))
	}
	if sum.GitBranch != "" {
		fmt.Fprintf(&b, "- **Git Branch:** `%s`\n", red.Redact(SanitizeWindowTitle(sum.GitBranch)))
	}
	fmt.Fprintf(&b, "- **Turns:** %d\n", sum.Turns)
	if sum.Outcome != "" {
		fmt.Fprintf(&b, "- **Outcome:** %s\n", red.Redact(SanitizeWindowTitle(sum.Outcome)))
	}
	if sum.Archived {
		b.WriteString("- **Archived:** true\n")
	}
	if !sum.UpdatedAt.IsZero() {
		fmt.Fprintf(&b, "- **Updated:** %s\n", sum.UpdatedAt.UTC().Format(time.RFC3339))
	}
	b.WriteString("\n---\n\n")

	wroteBody := renderEventsMarkdown(&b, evs, red)
	if !wroteBody {
		renderHistoryMarkdown(&b, filepath.Join(sdir, historyName), red)
	}
	_, err = io.WriteString(w, b.String())
	return err
}

// ExportMarkdownFile writes a redacted Markdown transcript to destPath (or
// `<id>.md` in the current working directory when destPath is empty) at 0600
// permissions and returns the written path (SESS-10).
func ExportMarkdownFile(root, id, destPath string, r Redactor) (string, error) {
	if err := validSessionID(id); err != nil {
		return "", err
	}
	if strings.TrimSpace(destPath) == "" {
		destPath = id + ".md"
	}
	var buf bytes.Buffer
	if err := ExportMarkdown(root, id, &buf, r); err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(destPath), 0o700); err != nil {
		return "", err
	}
	if err := writeFileAtomic(destPath, buf.Bytes(), 0o600); err != nil {
		return "", err
	}
	return destPath, nil
}

func renderEventsMarkdown(b *strings.Builder, evs []Event, red Redactor) bool {
	wrote := false
	currentTurn := -1
	var assistantBuf strings.Builder
	flushAssistant := func() {
		if assistantBuf.Len() == 0 {
			return
		}
		b.WriteString("### Assistant\n\n")
		b.WriteString(strings.TrimSpace(red.Redact(assistantBuf.String())))
		b.WriteString("\n\n")
		assistantBuf.Reset()
		wrote = true
	}

	for _, ev := range evs {
		if ev.Type != EventModelDelta {
			flushAssistant()
		}
		if ev.Turn > 0 && ev.Turn != currentTurn {
			currentTurn = ev.Turn
			fmt.Fprintf(b, "## Turn %d\n\n", currentTurn)
		}
		switch ev.Type {
		case EventUserTurn:
			if txt, ok := ev.Data["text"].(string); ok && strings.TrimSpace(txt) != "" {
				b.WriteString("### User\n\n")
				b.WriteString(strings.TrimSpace(red.Redact(txt)))
				b.WriteString("\n\n")
				wrote = true
			}
		case EventModelDelta:
			if txt, ok := ev.Data["text"].(string); ok {
				assistantBuf.WriteString(txt)
			}
		case EventToolCall:
			name, _ := ev.Data["name"].(string)
			args := redactAny(red, ev.Data["args"])
			argJSON, _ := json.Marshal(args)
			fmt.Fprintf(b, "- **Tool call:** `%s` `%s`\n", red.Redact(SanitizeWindowTitle(name)), red.Redact(string(argJSON)))
			wrote = true
		case EventToolResult:
			name, _ := ev.Data["name"].(string)
			okVal, _ := ev.Data["ok"].(bool)
			status := "ok"
			if !okVal {
				if _, hasOK := ev.Data["ok"]; hasOK {
					status = "error"
				}
			}
			if outStr, hasOut := ev.Data["output"].(string); hasOut && outStr != "" {
				fmt.Fprintf(b, "- **Tool result:** `%s` (%s)\n\n```\n%s\n```\n\n",
					red.Redact(SanitizeWindowTitle(name)), status, strings.TrimSpace(red.Redact(outStr)))
			} else {
				fmt.Fprintf(b, "- **Tool result:** `%s` (%s)\n", red.Redact(SanitizeWindowTitle(name)), status)
			}
			wrote = true
		case EventOutcome:
			o, _ := ev.Data["outcome"].(string)
			reason, _ := ev.Data["reason"].(string)
			if o != "" {
				if reason != "" {
					fmt.Fprintf(b, "\n*Outcome: %s — %s*\n\n", red.Redact(SanitizeWindowTitle(o)), red.Redact(SanitizeWindowTitle(reason)))
				} else {
					fmt.Fprintf(b, "\n*Outcome: %s*\n\n", red.Redact(SanitizeWindowTitle(o)))
				}
				wrote = true
			}
		}
	}
	flushAssistant()
	return wrote
}

func renderHistoryMarkdown(b *strings.Builder, histPath string, red Redactor) {
	raw, err := os.ReadFile(histPath)
	if err != nil || len(raw) <= 2 {
		return
	}
	type fnCall struct {
		Name string         `json:"name"`
		Args map[string]any `json:"args"`
	}
	type fnResp struct {
		Name     string         `json:"name"`
		Response map[string]any `json:"response"`
	}
	type part struct {
		Text             string  `json:"text"`
		Thought          bool    `json:"thought"`
		FunctionCall     *fnCall `json:"functionCall"`
		FunctionResponse *fnResp `json:"functionResponse"`
	}
	type content struct {
		Role  string `json:"role"`
		Parts []part `json:"parts"`
	}
	var items []content
	if err := json.Unmarshal(raw, &items); err != nil {
		return
	}
	turn := 0
	for _, c := range items {
		isUser := c.Role == "user"
		hasText := false
		hasToolResp := false
		for _, p := range c.Parts {
			if p.FunctionResponse != nil {
				hasToolResp = true
			}
			if p.Text != "" && !p.Thought {
				hasText = true
			}
		}
		if isUser && hasText && !hasToolResp {
			turn++
			fmt.Fprintf(b, "## Turn %d\n\n### User\n\n", turn)
			for _, p := range c.Parts {
				if p.Text != "" && !p.Thought {
					b.WriteString(strings.TrimSpace(red.Redact(p.Text)))
					b.WriteString("\n\n")
				}
			}
			continue
		}
		if c.Role == "model" {
			var txt strings.Builder
			for _, p := range c.Parts {
				if p.Text != "" && !p.Thought {
					txt.WriteString(p.Text)
				}
			}
			if txt.Len() > 0 {
				b.WriteString("### Assistant\n\n")
				b.WriteString(strings.TrimSpace(red.Redact(txt.String())))
				b.WriteString("\n\n")
			}
			for _, p := range c.Parts {
				if p.FunctionCall != nil {
					argJSON, _ := json.Marshal(redactMap(red, p.FunctionCall.Args))
					fmt.Fprintf(b, "- **Tool call:** `%s` `%s`\n", red.Redact(SanitizeWindowTitle(p.FunctionCall.Name)), red.Redact(string(argJSON)))
				}
			}
		}
	}
}

// ExportZip writes a portable, secret-redacted `.zip` archive of session id to w (SESS-10).
// Lock files and symlinks are never included. All text and JSON string values
// pass through internal/redact (plus optional r).
func ExportZip(root, id string, w io.Writer, r Redactor) error {
	if err := validSessionID(id); err != nil {
		return err
	}
	sdir := filepath.Join(root, id)
	m, err := readMeta(sdir)
	if err != nil {
		return err
	}
	if m.Schema > SchemaVersion {
		return errs.New(errs.ReasonSchemaTooNew,
			fmt.Sprintf("session %s was written by schema %d; this build understands %d", id, m.Schema, SchemaVersion),
			map[string]string{"session": id, "found": fmt.Sprint(m.Schema), "supported": fmt.Sprint(SchemaVersion)})
	}
	red := layeredRedactor{extra: r}

	zw := zip.NewWriter(w)

	writeEntry := func(name string, data []byte) error {
		hdr := &zip.FileHeader{
			Name:     name,
			Method:   zip.Deflate,
			Modified: time.Now().UTC(),
		}
		hdr.SetMode(0o600)
		ew, err := zw.CreateHeader(hdr)
		if err != nil {
			return err
		}
		_, err = ew.Write(data)
		return err
	}

	// 1. meta.json (upgraded to SchemaVersion and redacted).
	exportMeta := m
	exportMeta.ID = id
	exportMeta.Schema = SchemaVersion
	exportMeta.Title = SanitizeWindowTitle(red.Redact(exportMeta.Title))
	exportMeta.GitBranch = SanitizeWindowTitle(red.Redact(exportMeta.GitBranch))
	metaBytes, err := json.MarshalIndent(exportMeta, "", "  ")
	if err != nil {
		_ = zw.Close()
		return err
	}
	if err := writeEntry(metaName, metaBytes); err != nil {
		_ = zw.Close()
		return err
	}

	// 2. events.jsonl (parsed & deeply redacted).
	evs, err := readEventsFile(filepath.Join(sdir, logName))
	if err != nil {
		_ = zw.Close()
		return err
	}
	if len(evs) > 0 {
		var evBuf bytes.Buffer
		for _, ev := range evs {
			ev.Data = redactMap(red, ev.Data)
			line, merr := json.Marshal(ev)
			if merr != nil {
				_ = zw.Close()
				return merr
			}
			evBuf.Write(line)
			evBuf.WriteByte('\n')
		}
		if err := writeEntry(logName, evBuf.Bytes()); err != nil {
			_ = zw.Close()
			return err
		}
	}

	// 3. history.json (if present, deeply redacted while preserving JSON structure).
	if rawHist, herr := os.ReadFile(filepath.Join(sdir, historyName)); herr == nil && len(rawHist) > 0 {
		redHist, rerr := redactJSONBytes(red, rawHist)
		if rerr != nil {
			_ = zw.Close()
			return rerr
		}
		if err := writeEntry(historyName, redHist); err != nil {
			_ = zw.Close()
			return err
		}
	}

	// 4. workdir (if present, redacted).
	if wdBytes, werr := os.ReadFile(filepath.Join(sdir, workdirName)); werr == nil {
		wd := strings.TrimSpace(red.Redact(string(wdBytes)))
		if wd != "" {
			if err := writeEntry(workdirName, []byte(wd)); err != nil {
				_ = zw.Close()
				return err
			}
		}
	}

	// 5. artifacts/ (regular files only, symlinks skipped, text redacted, sorted).
	artRoot := filepath.Join(sdir, artifactsName)
	if fi, serr := os.Lstat(artRoot); serr == nil && fi.IsDir() && fi.Mode()&os.ModeSymlink == 0 {
		var rels []string
		err := filepath.WalkDir(artRoot, func(p string, d fs.DirEntry, werr error) error {
			if werr != nil {
				return werr
			}
			if p == artRoot {
				return nil
			}
			if d.Type()&os.ModeSymlink != 0 {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if d.IsDir() {
				return nil
			}
			rel, rerr := filepath.Rel(artRoot, p)
			if rerr != nil {
				return rerr
			}
			rels = append(rels, rel)
			return nil
		})
		if err != nil {
			_ = zw.Close()
			return err
		}
		sort.Strings(rels)
		for _, rel := range rels {
			abs := filepath.Join(artRoot, rel)
			data, rerr := os.ReadFile(abs)
			if rerr != nil {
				_ = zw.Close()
				return rerr
			}
			if !workspace.IsBinary(data) {
				data = []byte(red.Redact(string(data)))
			}
			entryName := path.Join(artifactsName, filepath.ToSlash(rel))
			if err := writeEntry(entryName, data); err != nil {
				_ = zw.Close()
				return err
			}
		}
	}

	return zw.Close()
}

// ExportZipFile writes a portable, redacted `.zip` archive of session id to
// destPath (or `<id>.zip` in the current directory when destPath is empty) at
// 0600 permissions and returns the written path (SESS-10).
func ExportZipFile(root, id, destPath string, r Redactor) (string, error) {
	if err := validSessionID(id); err != nil {
		return "", err
	}
	if strings.TrimSpace(destPath) == "" {
		destPath = id + ".zip"
	}
	var buf bytes.Buffer
	if err := ExportZip(root, id, &buf, r); err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(destPath), 0o700); err != nil {
		return "", err
	}
	if err := writeFileAtomic(destPath, buf.Bytes(), 0o600); err != nil {
		return "", err
	}
	return destPath, nil
}

func redactJSONBytes(red Redactor, raw []byte) ([]byte, error) {
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, err
	}
	v = redactAny(red, v)
	return json.Marshal(v)
}

func redactJSONBytesPreserve(red Redactor, raw []byte) ([]byte, error) {
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, err
	}
	rv, changed := redactAnyTracked(red, v)
	if !changed {
		return raw, nil
	}
	return json.Marshal(rv)
}

// ImportZip validates and imports a portable `.zip` session archive into root.
// All unsafe paths (zip-slip, `..`, absolute paths, backslashes, symlinks,
// special files, unknown entries, oversized entries, or unsafe meta.json IDs)
// are rejected with AIP-193 SESSION_IMPORT_UNSAFE before committing anything to
// root (SESS-10, SEC-1).
func ImportZip(root, zipPath string, opts ImportOptions) (Summary, error) {
	f, err := os.Open(zipPath)
	if err != nil {
		return Summary{}, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return Summary{}, err
	}
	return ImportZipReader(root, f, fi.Size(), opts)
}

// ImportZipReader validates and imports a session archive from ra/size into root (SESS-10).
func ImportZipReader(root string, ra io.ReaderAt, size int64, opts ImportOptions) (Summary, error) {
	zr, err := zip.NewReader(ra, size)
	if err != nil {
		return Summary{}, unsafeImportErr("archive is not a valid zip file: "+err.Error(), "")
	}

	maxEntries := opts.MaxEntries
	if maxEntries <= 0 || maxEntries > MaxImportEntries {
		maxEntries = MaxImportEntries
	}
	maxFile := opts.MaxFileBytes
	if maxFile <= 0 || maxFile > MaxImportFileBytes {
		maxFile = MaxImportFileBytes
	}
	maxTotal := opts.MaxTotalBytes
	if maxTotal <= 0 || maxTotal > MaxImportTotalBytes {
		maxTotal = MaxImportTotalBytes
	}

	if len(zr.File) == 0 {
		return Summary{}, unsafeImportErr("archive is empty", "")
	}
	if len(zr.File) > maxEntries {
		return Summary{}, unsafeImportErr(
			fmt.Sprintf("archive contains %d entries (limit %d)", len(zr.File), maxEntries), "")
	}

	if err := os.MkdirAll(root, 0o700); err != nil {
		return Summary{}, err
	}
	stageDir, err := os.MkdirTemp(root, ".import-tmp-*")
	if err != nil {
		return Summary{}, err
	}
	committed := false
	defer func() {
		if !committed {
			_ = os.RemoveAll(stageDir)
		}
	}()
	if err := os.Chmod(stageDir, 0o700); err != nil {
		return Summary{}, err
	}

	seen := map[string]bool{}
	var totalBytes int64
	hasMeta := false
	red := layeredRedactor{extra: opts.Redactor}

	for _, zf := range zr.File {
		cleanRel, err := validateZipEntry(zf, maxFile)
		if err != nil {
			return Summary{}, err
		}
		if seen[cleanRel] {
			return Summary{}, unsafeImportErr("archive contains duplicate entry", zf.Name)
		}
		seen[cleanRel] = true

		dest := filepath.Join(stageDir, filepath.FromSlash(cleanRel))
		// Defense-in-depth containment check against stageDir.
		if !isStrictlyUnder(stageDir, dest) {
			return Summary{}, unsafeImportErr("archive entry escapes target directory", zf.Name)
		}

		if zf.FileInfo().IsDir() {
			if err := os.MkdirAll(dest, 0o700); err != nil {
				return Summary{}, err
			}
			continue
		}

		if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
			return Summary{}, err
		}

		remaining := maxTotal - totalBytes
		limit := maxFile
		if remaining < limit {
			limit = remaining
		}
		if limit < 0 {
			return Summary{}, unsafeImportErr("archive exceeds total uncompressed size limit", zf.Name)
		}

		rc, err := zf.Open()
		if err != nil {
			return Summary{}, unsafeImportErr("cannot read archive entry: "+err.Error(), zf.Name)
		}
		data, rerr := io.ReadAll(io.LimitReader(rc, limit+1))
		cerr := rc.Close()
		if rerr != nil {
			return Summary{}, unsafeImportErr("failed reading archive entry: "+rerr.Error(), zf.Name)
		}
		if cerr != nil {
			return Summary{}, unsafeImportErr("failed closing archive entry: "+cerr.Error(), zf.Name)
		}
		if int64(len(data)) > maxFile {
			return Summary{}, unsafeImportErr(
				fmt.Sprintf("archive entry exceeds per-file limit (%d bytes)", maxFile), zf.Name)
		}
		totalBytes += int64(len(data))
		if totalBytes > maxTotal {
			return Summary{}, unsafeImportErr(
				fmt.Sprintf("archive exceeds total uncompressed size limit (%d bytes)", maxTotal), zf.Name)
		}

		if cleanRel == metaName {
			hasMeta = true
		} else if cleanRel == workdirName {
			data = []byte(strings.TrimSpace(red.Redact(string(data))))
		} else if strings.HasPrefix(cleanRel, artifactsName+"/") && !workspace.IsBinary(data) {
			data = []byte(red.Redact(string(data)))
		}
		if err := writeFileAtomic(dest, data, 0o600); err != nil {
			return Summary{}, err
		}
	}

	if !hasMeta {
		return Summary{}, unsafeImportErr("archive is missing required meta.json", metaName)
	}

	// Validate meta.json schema & target session ID before committing.
	m, err := readMeta(stageDir)
	if err != nil {
		return Summary{}, unsafeImportErr("archive meta.json is invalid: "+err.Error(), metaName)
	}
	if m.Schema > SchemaVersion {
		return Summary{}, errs.New(errs.ReasonSchemaTooNew,
			fmt.Sprintf("archived session uses schema %d; this build understands %d", m.Schema, SchemaVersion),
			map[string]string{"found": fmt.Sprint(m.Schema), "supported": fmt.Sprint(SchemaVersion)})
	}
	if m.Schema < 1 {
		return Summary{}, unsafeImportErr(fmt.Sprintf("archive has invalid schema version %d", m.Schema), metaName)
	}

	targetID := strings.TrimSpace(opts.TargetID)
	if targetID == "" {
		targetID = strings.TrimSpace(m.ID)
	}
	if err := validSessionID(targetID); err != nil {
		return Summary{}, unsafeImportErr("archive contains unsafe session id", targetID)
	}

	// Validate & redact events.jsonl and history.json strictly if present.
	if evPath := filepath.Join(stageDir, logName); fileExists(evPath) {
		if err := validateAndRedactEventsJSONL(evPath, red); err != nil {
			return Summary{}, unsafeImportErr("archive events.jsonl is corrupt: "+err.Error(), logName)
		}
	}
	if hPath := filepath.Join(stageDir, historyName); fileExists(hPath) {
		raw, err := os.ReadFile(hPath)
		if err != nil {
			return Summary{}, err
		}
		var arr []json.RawMessage
		if err := json.Unmarshal(raw, &arr); err != nil {
			return Summary{}, unsafeImportErr("archive history.json is corrupt: "+err.Error(), historyName)
		}
		scrubbed, rerr := redactJSONBytesPreserve(red, raw)
		if rerr != nil {
			return Summary{}, unsafeImportErr("archive history.json could not be redacted: "+rerr.Error(), historyName)
		}
		if err := writeFileAtomic(hPath, scrubbed, 0o600); err != nil {
			return Summary{}, err
		}
	}

	// Migrate older schema forward inside the staging directory before publishing
	// without probing arbitrary host filesystem paths from untrusted workdir.
	if m.Schema < SchemaVersion {
		if err := applyMigrations(stageDir, m.Schema, SchemaVersion, importMigrations); err != nil {
			return Summary{}, err
		}
		if updated, rerr := readMeta(stageDir); rerr == nil {
			m = updated
		}
	}

	// Sanitize & redact metadata fields and stamp final ID & schema.
	m.ID = targetID
	m.Schema = SchemaVersion
	m.Title = SanitizeWindowTitle(red.Redact(m.Title))
	m.GitBranch = SanitizeWindowTitle(red.Redact(m.GitBranch))
	if err := writeMeta(stageDir, m); err != nil {
		return Summary{}, err
	}

	finalDir := filepath.Join(root, targetID)
	if !isStrictlyUnder(root, finalDir) {
		return Summary{}, unsafeImportErr("target session directory escapes sessions root", targetID)
	}
	if _, err := os.Lstat(finalDir); err == nil {
		return Summary{}, fmt.Errorf("session %q already exists (pass --id=<new-id> to import under a new id)", targetID)
	}
	if err := os.Rename(stageDir, finalDir); err != nil {
		return Summary{}, err
	}
	committed = true

	sum, err := Inspect(root, targetID)
	if err != nil {
		return Summary{ID: targetID, Schema: m.Schema, Title: m.Title, GitBranch: m.GitBranch}, nil
	}
	return sum, nil
}

func validateZipEntry(zf *zip.File, maxFile int64) (string, error) {
	raw := zf.Name
	if raw == "" {
		return "", unsafeImportErr("archive contains empty entry name", raw)
	}
	if strings.ContainsRune(raw, '\x00') {
		return "", unsafeImportErr("archive entry name contains NUL byte", raw)
	}
	if strings.ContainsRune(raw, '\\') {
		return "", unsafeImportErr("archive entry name contains backslash", raw)
	}
	if strings.HasPrefix(raw, "/") {
		return "", unsafeImportErr("archive entry uses absolute path", raw)
	}
	if len(raw) >= 2 && raw[1] == ':' {
		return "", unsafeImportErr("archive entry uses drive-prefixed path", raw)
	}

	mode := zf.Mode()
	if mode&os.ModeSymlink != 0 {
		return "", unsafeImportErr("archive entry is a symlink", raw)
	}
	const forbiddenMode = os.ModeDevice | os.ModeNamedPipe | os.ModeSocket | os.ModeCharDevice | os.ModeIrregular | os.ModeSetuid | os.ModeSetgid | os.ModeSticky
	if mode&forbiddenMode != 0 {
		return "", unsafeImportErr("archive entry has unsupported special file mode", raw)
	}

	trimmed := strings.TrimSuffix(raw, "/")
	if trimmed == "" {
		return "", unsafeImportErr("archive entry resolves to root directory", raw)
	}
	segs := strings.Split(trimmed, "/")
	for _, seg := range segs {
		if seg == "" || seg == "." || seg == ".." {
			return "", unsafeImportErr("archive entry contains path traversal or empty segment", raw)
		}
		for _, r := range seg {
			if r < 0x20 || (r >= 0x7f && r <= 0x9f) {
				return "", unsafeImportErr("archive entry contains control character", raw)
			}
		}
	}

	clean := path.Clean(trimmed)
	if clean != trimmed || strings.HasPrefix(clean, "/") || strings.HasPrefix(clean, "..") {
		return "", unsafeImportErr("archive entry path is not normalized", raw)
	}

	if !isAllowedSessionArchiveEntry(clean, zf.FileInfo().IsDir()) {
		return "", unsafeImportErr("archive contains unsupported session entry", raw)
	}

	if !zf.FileInfo().IsDir() && zf.UncompressedSize64 > uint64(maxFile) {
		return "", unsafeImportErr(
			fmt.Sprintf("archive entry declares size %d exceeding limit %d", zf.UncompressedSize64, maxFile), raw)
	}

	return clean, nil
}

func isAllowedSessionArchiveEntry(clean string, isDir bool) bool {
	if isDir {
		return clean == artifactsName || strings.HasPrefix(clean, artifactsName+"/")
	}
	switch clean {
	case metaName, logName, historyName, workdirName:
		return true
	}
	return strings.HasPrefix(clean, artifactsName+"/")
}

func isStrictlyUnder(root, target string) bool {
	absRoot, err1 := filepath.Abs(root)
	absTarget, err2 := filepath.Abs(target)
	if err1 != nil || err2 != nil {
		return false
	}
	rel, err := filepath.Rel(absRoot, absTarget)
	if err != nil {
		return false
	}
	return rel != "" && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator))
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// validateAndRedactEventsJSONL ensures every non-empty line in an imported
// archive's events.jsonl is valid JSON (unlike live-log torn-tail recovery, an
// archive must not smuggle trailing garbage or a single corrupt line) and
// rewrites the file with every event payload scrubbed through red.
func validateAndRedactEventsJSONL(p string, red Redactor) error {
	raw, err := os.ReadFile(p)
	if err != nil {
		return err
	}
	var out bytes.Buffer
	for i, line := range bytes.Split(raw, []byte("\n")) {
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) == 0 {
			continue
		}
		var ev Event
		if err := json.Unmarshal(trimmed, &ev); err != nil {
			return fmt.Errorf("line %d: %w", i+1, err)
		}
		ev.Data = redactMap(red, ev.Data)
		b, err := json.Marshal(ev)
		if err != nil {
			return fmt.Errorf("line %d: %w", i+1, err)
		}
		out.Write(b)
		out.WriteByte('\n')
	}
	return writeFileAtomic(p, out.Bytes(), 0o600)
}

func unsafeImportErr(msg, entry string) error {
	md := map[string]string{}
	if entry != "" {
		md["entry"] = redact.Redact(SanitizePath(entry))
	}
	return errs.New(errs.ReasonSessionImportUnsafe, msg, md)
}
