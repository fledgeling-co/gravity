package session

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/fledgeling-co/gravity/internal/redact"
)

// SortField chooses the ordering returned by List (SESS-9).
type SortField string

const (
	SortUpdated SortField = "updated"
	SortTitle   SortField = "title"
	SortTurns   SortField = "turns"
	SortID      SortField = "id"
)

// Summary is a fast metadata + transcript projection of one persisted session
// directory for /resume, CLI listing, search, and resolution (SESS-8, SESS-9).
type Summary struct {
	ID           string
	Schema       int
	Title        string
	WorkDir      string
	GitBranch    string
	Turns        int
	Events       int
	Outcome      string
	UpdatedAt    time.Time
	Archived     bool
	Settled      bool
	SnoozedUntil time.Time
	Locked       bool
	HasHistory   bool
}

// Query configures session listing, filtering, full-text search, and sorting (SESS-9).
type Query struct {
	WorkDir         string    // when non-empty, restrict to this canonicalized directory
	IncludeArchived bool      // include archived sessions alongside active ones
	OnlyArchived    bool      // return only archived sessions
	Branch          string    // optional case-insensitive git_branch filter
	Text            string    // optional full-text query over metadata, events, and history
	SortBy          SortField // SortUpdated (default), SortTitle, SortTurns, SortID
	Limit           int       // <= 0 returns all matches
}

// SearchHit pairs a matching session Summary with full-text match count and a
// redacted, sanitized preview snippet (SESS-4, SESS-9).
type SearchHit struct {
	Summary    Summary
	MatchCount int
	Snippet    string
}

// TurnSummary describes one user turn in a session for `/fork --pick` (SESS-10).
type TurnSummary struct {
	Turn      int
	Prompt    string
	ToolCalls int
	Outcome   string
	Time      time.Time
}

// List scans root and returns persisted sessions matching q, ordered by q.SortBy
// (defaulting to most recently updated first). Missing root returns (nil, nil).
func List(root string, q Query) ([]Summary, error) {
	hits, err := searchInternal(root, q)
	if err != nil {
		return nil, err
	}
	out := make([]Summary, len(hits))
	for i, h := range hits {
		out[i] = h.Summary
	}
	return out, nil
}

// SearchAll runs full-text search across persisted sessions under root using
// tokenized multi-term AND matching (supporting quoted phrases) over metadata,
// JSONL events, and saved history (SESS-4, SESS-9).
func SearchAll(root string, q Query) ([]SearchHit, error) {
	return searchInternal(root, q)
}

func searchInternal(root string, q Query) ([]SearchHit, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}

	wantWD := ""
	if strings.TrimSpace(q.WorkDir) != "" {
		if wd, werr := canonicalDir(q.WorkDir); werr == nil {
			wantWD = wd
		} else {
			wantWD = q.WorkDir
		}
	}
	wantBranch := strings.ToLower(strings.TrimSpace(q.Branch))
	terms := parseQueryTerms(q.Text)

	var hits []SearchHit
	for _, e := range entries {
		if !e.IsDir() || validSessionID(e.Name()) != nil {
			continue
		}
		sdir := filepath.Join(root, e.Name())
		sum, evs, histText, ok := inspectSessionDir(sdir, e.Name(), len(terms) > 0)
		if !ok {
			continue
		}
		if q.OnlyArchived {
			if !sum.Archived {
				continue
			}
		} else if !q.IncludeArchived && sum.Archived {
			continue
		}
		if wantWD != "" {
			recWD := ""
			if sum.WorkDir != "" {
				if c, cerr := canonicalDir(sum.WorkDir); cerr == nil {
					recWD = c
				} else {
					recWD = sum.WorkDir
				}
			}
			if recWD != wantWD {
				continue
			}
		}
		if wantBranch != "" && strings.ToLower(sum.GitBranch) != wantBranch {
			continue
		}
		if len(terms) > 0 {
			count, snippet, matched := matchSessionTerms(sum, evs, histText, terms)
			if !matched {
				continue
			}
			hits = append(hits, SearchHit{
				Summary:    sum,
				MatchCount: count,
				Snippet:    snippet,
			})
			continue
		}
		hits = append(hits, SearchHit{Summary: sum})
	}

	sortHits(hits, q.SortBy)
	if q.Limit > 0 && len(hits) > q.Limit {
		hits = hits[:q.Limit]
	}
	return hits, nil
}

func sortHits(hits []SearchHit, by SortField) {
	sort.Slice(hits, func(i, j int) bool {
		a, b := hits[i].Summary, hits[j].Summary
		switch by {
		case SortTitle:
			ta, tb := strings.ToLower(displayTitle(a)), strings.ToLower(displayTitle(b))
			if ta != tb {
				return ta < tb
			}
			if !a.UpdatedAt.Equal(b.UpdatedAt) {
				return a.UpdatedAt.After(b.UpdatedAt)
			}
			return a.ID > b.ID
		case SortTurns:
			if a.Turns != b.Turns {
				return a.Turns > b.Turns
			}
			if !a.UpdatedAt.Equal(b.UpdatedAt) {
				return a.UpdatedAt.After(b.UpdatedAt)
			}
			return a.ID > b.ID
		case SortID:
			return a.ID < b.ID
		default: // SortUpdated
			if !a.UpdatedAt.Equal(b.UpdatedAt) {
				return a.UpdatedAt.After(b.UpdatedAt)
			}
			return a.ID > b.ID
		}
	})
}

func displayTitle(s Summary) string {
	if s.Title != "" {
		return s.Title
	}
	return s.ID
}

// ResolveSession resolves an explicit session identifier, unique ID prefix, or
// title (exact or unique substring) under root, preferring sessions in cwd
// when non-empty (SESS-9).
func ResolveSession(root, cwd, idOrTitle string) (Summary, error) {
	needle := strings.TrimSpace(idOrTitle)
	if needle == "" {
		return Summary{}, fmt.Errorf("session identifier is empty")
	}
	all, err := List(root, Query{IncludeArchived: true, SortBy: SortUpdated})
	if err != nil {
		return Summary{}, err
	}
	if len(all) == 0 {
		return Summary{}, fmt.Errorf("no session matching %q", needle)
	}

	wantWD := ""
	if strings.TrimSpace(cwd) != "" {
		if c, cerr := canonicalDir(cwd); cerr == nil {
			wantWD = c
		} else {
			wantWD = cwd
		}
	}
	inCWD := func(s Summary) bool {
		if wantWD == "" || s.WorkDir == "" {
			return false
		}
		c, cerr := canonicalDir(s.WorkDir)
		if cerr != nil {
			return s.WorkDir == wantWD
		}
		return c == wantWD
	}

	// 1. Exact ID match.
	for _, s := range all {
		if s.ID == needle {
			return s, nil
		}
	}

	// 2. Prefix ID match (disambiguate by cwd if unique there).
	var idPrefix []Summary
	for _, s := range all {
		if strings.HasPrefix(s.ID, needle) {
			idPrefix = append(idPrefix, s)
		}
	}
	if len(idPrefix) == 1 {
		return idPrefix[0], nil
	}
	if len(idPrefix) > 1 {
		if wantWD != "" {
			var local []Summary
			for _, s := range idPrefix {
				if inCWD(s) {
					local = append(local, s)
				}
			}
			if len(local) == 1 {
				return local[0], nil
			}
		}
		return Summary{}, fmt.Errorf("ambiguous session prefix %q matches %s", needle, joinIDs(idPrefix, 4))
	}

	// 3. Exact case-insensitive title match (prefer active in cwd, any in cwd, active globally, any globally).
	var exactTitle []Summary
	for _, s := range all {
		if s.Title != "" && strings.EqualFold(s.Title, needle) {
			exactTitle = append(exactTitle, s)
		}
	}
	if len(exactTitle) > 0 {
		return pickPreferred(exactTitle, inCWD), nil
	}

	// 4. Case-insensitive title substring match (must be unambiguous within cwd or globally).
	lowerNeedle := strings.ToLower(needle)
	var subTitle []Summary
	for _, s := range all {
		if s.Title != "" && strings.Contains(strings.ToLower(s.Title), lowerNeedle) {
			subTitle = append(subTitle, s)
		}
	}
	if len(subTitle) == 1 {
		return subTitle[0], nil
	}
	if len(subTitle) > 1 {
		if wantWD != "" {
			var local []Summary
			for _, s := range subTitle {
				if inCWD(s) {
					local = append(local, s)
				}
			}
			if len(local) == 1 {
				return local[0], nil
			}
		}
		return Summary{}, fmt.Errorf("ambiguous session title %q matches %s", needle, joinIDs(subTitle, 4))
	}

	return Summary{}, fmt.Errorf("no session matching %q", needle)
}

func pickPreferred(cands []Summary, inCWD func(Summary) bool) Summary {
	// cands is already sorted newest-first.
	for _, s := range cands {
		if inCWD(s) && !s.Archived {
			return s
		}
	}
	for _, s := range cands {
		if inCWD(s) {
			return s
		}
	}
	for _, s := range cands {
		if !s.Archived {
			return s
		}
	}
	return cands[0]
}

func joinIDs(list []Summary, limit int) string {
	n := len(list)
	if n > limit {
		n = limit
	}
	ids := make([]string, n)
	for i := 0; i < n; i++ {
		ids[i] = list[i].ID
	}
	out := strings.Join(ids, ", ")
	if len(list) > limit {
		out += fmt.Sprintf(" (+%d more)", len(list)-limit)
	}
	return out
}

// Inspect returns the Summary for a single session ID without taking a writer lock.
func Inspect(root, id string) (Summary, error) {
	if err := validSessionID(id); err != nil {
		return Summary{}, err
	}
	sdir := filepath.Join(root, id)
	m, err := readMeta(sdir)
	if err != nil {
		return Summary{}, err
	}
	if m.Schema > SchemaVersion {
		return Summary{}, fmt.Errorf("session %s uses schema %d (supported %d)", id, m.Schema, SchemaVersion)
	}
	sum, _, _, ok := inspectSessionDir(sdir, id, false)
	if !ok {
		return Summary{}, fmt.Errorf("session %q could not be read", id)
	}
	return sum, nil
}

// ListTurns returns per-turn summaries for a session directory, suitable for
// `/fork --pick` (SESS-10).
func ListTurns(root, id string) ([]TurnSummary, error) {
	if err := validSessionID(id); err != nil {
		return nil, err
	}
	sdir := filepath.Join(root, id)
	if _, err := readMeta(sdir); err != nil {
		return nil, err
	}
	evs, err := readEventsFile(filepath.Join(sdir, logName))
	if err != nil {
		return nil, err
	}
	turns := summarizeTurnsFromEvents(evs)
	if len(turns) == 0 {
		turns = summarizeTurnsFromHistory(filepath.Join(sdir, historyName))
	}
	return turns, nil
}

// Turns returns per-turn summaries for this open session (SESS-10).
func (s *Session) Turns() ([]TurnSummary, error) {
	evs, err := s.Events()
	if err != nil {
		return nil, err
	}
	turns := summarizeTurnsFromEvents(evs)
	if len(turns) == 0 {
		turns = summarizeTurnsFromHistory(filepath.Join(s.Dir, historyName))
	}
	return turns, nil
}

func summarizeTurnsFromEvents(evs []Event) []TurnSummary {
	byTurn := map[int]*TurnSummary{}
	var order []int
	ensure := func(t int) *TurnSummary {
		ts, ok := byTurn[t]
		if !ok {
			ts = &TurnSummary{Turn: t}
			byTurn[t] = ts
			order = append(order, t)
		}
		return ts
	}
	for _, ev := range evs {
		if ev.Turn <= 0 {
			continue
		}
		ts := ensure(ev.Turn)
		if ts.Time.IsZero() && !ev.Time.IsZero() {
			ts.Time = ev.Time
		}
		switch ev.Type {
		case EventUserTurn:
			if txt, ok := ev.Data["text"].(string); ok && txt != "" && ts.Prompt == "" {
				ts.Prompt = AutoTitle(redact.Redact(txt))
			}
		case EventToolCall:
			ts.ToolCalls++
		case EventOutcome:
			if o, ok := ev.Data["outcome"].(string); ok && o != "" {
				ts.Outcome = SanitizeWindowTitle(o)
			}
		}
	}
	sort.Ints(order)
	out := make([]TurnSummary, 0, len(order))
	for _, t := range order {
		out = append(out, *byTurn[t])
	}
	return out
}

func summarizeTurnsFromHistory(histPath string) []TurnSummary {
	raw, err := os.ReadFile(histPath)
	if err != nil || len(raw) <= 2 {
		return nil
	}
	type part struct {
		Text             string          `json:"text"`
		FunctionResponse json.RawMessage `json:"functionResponse"`
	}
	type content struct {
		Role  string `json:"role"`
		Parts []part `json:"parts"`
	}
	var items []content
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil
	}
	var out []TurnSummary
	turn := 0
	for _, c := range items {
		if c.Role != "user" {
			continue
		}
		var texts []string
		hasToolResp := false
		for _, p := range c.Parts {
			if len(p.FunctionResponse) > 0 && string(p.FunctionResponse) != "null" {
				hasToolResp = true
			}
			if p.Text != "" {
				texts = append(texts, p.Text)
			}
		}
		if hasToolResp || len(c.Parts) == 0 {
			continue
		}
		turn++
		out = append(out, TurnSummary{
			Turn:   turn,
			Prompt: AutoTitle(redact.Redact(strings.Join(texts, " "))),
		})
	}
	return out
}

func inspectSessionDir(sdir, id string, collectHistory bool) (Summary, []Event, string, bool) {
	m, err := readMeta(sdir)
	if err != nil || m.Schema > SchemaVersion {
		return Summary{}, nil, "", false
	}
	sum := Summary{
		ID:           id,
		Schema:       m.Schema,
		Title:        SanitizeWindowTitle(m.Title),
		GitBranch:    SanitizeWindowTitle(m.GitBranch),
		Archived:     m.Archived,
		Settled:      m.Settled,
		SnoozedUntil: m.SnoozedUntil,
		Locked:       lockedByLiveWriter(sdir),
	}
	if wdBytes, werr := os.ReadFile(filepath.Join(sdir, workdirName)); werr == nil {
		sum.WorkDir = strings.TrimSpace(string(wdBytes))
	}

	// Track latest modification timestamp across session files.
	for _, name := range []string{metaName, logName, historyName} {
		if fi, serr := os.Stat(filepath.Join(sdir, name)); serr == nil {
			if fi.ModTime().After(sum.UpdatedAt) {
				sum.UpdatedAt = fi.ModTime()
			}
			if name == historyName && fi.Size() > 2 {
				sum.HasHistory = true
			}
		}
	}

	evs, _ := readEventsFile(filepath.Join(sdir, logName))
	sum.Events = len(evs)
	maxTurn := 0
	userTurns := 0
	firstPrompt := ""
	for _, ev := range evs {
		if ev.Time.After(sum.UpdatedAt) {
			sum.UpdatedAt = ev.Time
		}
		if ev.Turn > maxTurn {
			maxTurn = ev.Turn
		}
		switch ev.Type {
		case EventUserTurn:
			userTurns++
			if firstPrompt == "" {
				if txt, ok := ev.Data["text"].(string); ok && txt != "" {
					firstPrompt = txt
				}
			}
		case EventOutcome:
			if o, ok := ev.Data["outcome"].(string); ok && o != "" {
				sum.Outcome = SanitizeWindowTitle(o)
			}
		}
	}
	sum.Turns = maxTurn
	if userTurns > sum.Turns {
		sum.Turns = userTurns
	}

	var histText string
	if sum.HasHistory && (sum.Turns == 0 || (sum.Title == "" && firstPrompt == "") || collectHistory) {
		hTurns, hPrompt, hAll := scanHistory(filepath.Join(sdir, historyName), collectHistory)
		if sum.Turns == 0 {
			sum.Turns = hTurns
		}
		if firstPrompt == "" {
			firstPrompt = hPrompt
		}
		histText = hAll
	}
	if sum.Title == "" && firstPrompt != "" {
		sum.Title = AutoTitle(redact.Redact(firstPrompt))
	}
	return sum, evs, histText, true
}

func firstHistoryPrompt(histPath string) string {
	_, prompt, _ := scanHistory(histPath, false)
	return prompt
}

func scanHistory(histPath string, collectAll bool) (turns int, firstPrompt string, allText string) {
	raw, err := os.ReadFile(histPath)
	if err != nil || len(raw) <= 2 {
		return 0, "", ""
	}
	type part struct {
		Text             string          `json:"text"`
		FunctionResponse json.RawMessage `json:"functionResponse"`
	}
	type content struct {
		Role  string `json:"role"`
		Parts []part `json:"parts"`
	}
	var items []content
	if err := json.Unmarshal(raw, &items); err != nil {
		return 0, "", ""
	}
	var buf strings.Builder
	for _, c := range items {
		isUser := c.Role == "user"
		hasToolResp := false
		for _, p := range c.Parts {
			if len(p.FunctionResponse) > 0 && string(p.FunctionResponse) != "null" {
				hasToolResp = true
			}
		}
		isUserPrompt := isUser && !hasToolResp && len(c.Parts) > 0
		for _, p := range c.Parts {
			if p.Text != "" {
				if isUserPrompt && firstPrompt == "" {
					firstPrompt = p.Text
				}
				if collectAll {
					if buf.Len() > 0 {
						buf.WriteByte('\n')
					}
					buf.WriteString(p.Text)
				}
			}
		}
		if isUserPrompt {
			turns++
		}
	}
	return turns, firstPrompt, buf.String()
}

// parseQueryTerms splits q into lowercase search terms, keeping quoted phrases
// ("rate limiter") intact.
func parseQueryTerms(q string) []string {
	q = strings.TrimSpace(q)
	if q == "" {
		return nil
	}
	var terms []string
	var cur strings.Builder
	inQuote := false
	for _, r := range q {
		switch {
		case r == '"':
			if inQuote {
				if s := strings.ToLower(strings.TrimSpace(cur.String())); s != "" {
					terms = append(terms, s)
				}
				cur.Reset()
				inQuote = false
			} else {
				if s := strings.ToLower(strings.TrimSpace(cur.String())); s != "" {
					terms = append(terms, s)
				}
				cur.Reset()
				inQuote = true
			}
		case !inQuote && (r == ' ' || r == '\t' || r == '\n'):
			if s := strings.ToLower(strings.TrimSpace(cur.String())); s != "" {
				terms = append(terms, s)
			}
			cur.Reset()
		default:
			cur.WriteRune(r)
		}
	}
	if s := strings.ToLower(strings.TrimSpace(cur.String())); s != "" {
		terms = append(terms, s)
	}
	return terms
}

// matchSessionTerms evaluates multi-term AND full-text matching across session
// metadata, JSONL events, and history, returning match count and a safe snippet.
func matchSessionTerms(sum Summary, evs []Event, histText string, terms []string) (int, string, bool) {
	found := make([]bool, len(terms))
	matchCount := 0
	snippet := ""

	checkSource := func(src string, countAsHit bool) {
		if src == "" {
			return
		}
		lower := strings.ToLower(src)
		srcMatched := false
		for i, term := range terms {
			if strings.Contains(lower, term) {
				found[i] = true
				srcMatched = true
			}
		}
		if srcMatched && countAsHit {
			matchCount++
			if snippet == "" {
				snippet = makeSnippet(src, terms[0])
			}
		}
	}

	metaText := strings.Join([]string{sum.ID, sum.Title, sum.GitBranch, sum.WorkDir, sum.Outcome}, " ")
	checkSource(metaText, true)
	for _, ev := range evs {
		txt := eventText(ev)
		checkSource(txt, true)
	}
	if histText != "" {
		for _, line := range strings.Split(histText, "\n") {
			checkSource(line, true)
		}
	}

	for _, ok := range found {
		if !ok {
			return 0, "", false
		}
	}
	if matchCount == 0 {
		matchCount = 1
	}
	return matchCount, snippet, true
}

func makeSnippet(src, term string) string {
	clean := SanitizeWindowTitle(redact.Redact(src))
	if clean == "" {
		return ""
	}
	const maxLen = 80
	runes := []rune(clean)
	if len(runes) <= maxLen {
		return clean
	}
	lower := strings.ToLower(clean)
	idx := -1
	if term != "" {
		idx = strings.Index(lower, term)
	}
	if idx < 0 {
		return string(runes[:maxLen-1]) + "…"
	}
	runeIdx := utf8.RuneCountInString(lower[:idx])
	if runeIdx > len(runes) {
		runeIdx = len(runes)
	}
	start := runeIdx - 24
	if start < 0 {
		start = 0
	}
	end := start + maxLen
	if end > len(runes) {
		end = len(runes)
	}
	out := strings.TrimSpace(string(runes[start:end]))
	if start > 0 {
		out = "…" + out
	}
	if end < len(runes) {
		out = out + "…"
	}
	return out
}
