package ext

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"
)

// SkillEntry is an indexed SKILL.md skill with optional plugin namespace and
// source provenance (TUI-20).
type SkillEntry struct {
	Name        string // canonical short name (e.g. "design-craft")
	Namespace   string // owning plugin name (e.g. "fledgeling"), or "" for standalone
	Description string // one-line summary from SKILL.md frontmatter
	Path        string // absolute path to SKILL.md
	Source      string // provenance label ("user", "repo", or plugin name)
}

// ShortToken returns the short slash form (e.g. "/design-craft").
func (s SkillEntry) ShortToken() string {
	return "/" + s.Name
}

// QualifiedToken returns the plugin-namespaced slash form ("/plugin:skill")
// when Namespace is set, or ShortToken otherwise.
func (s SkillEntry) QualifiedToken() string {
	if s.Namespace == "" {
		return s.ShortToken()
	}
	return "/" + s.Namespace + ":" + s.Name
}

// SkillSource names one directory to scan for skills along with its optional
// plugin namespace and provenance label.
type SkillSource struct {
	Dir       string
	Namespace string
	Source    string
}

// DiscoverIndexedSkills scans sources in precedence order for subdirectories
// containing a SKILL.md. Standalone and plugin skills are both retained:
//
//   - The first skill seen for a given short name owns short-name resolution
//     (preserving user > repo > plugin precedence, EXT-7).
//   - Plugin skills with a Namespace are additionally retained under their
//     unique namespace:name key even if a higher-precedence skill owns the same
//     short name, so "/plugin:skill" always remains directly reachable (TUI-20).
func DiscoverIndexedSkills(sources []SkillSource) []SkillEntry {
	home, _ := os.UserHomeDir()
	seenShort := map[string]bool{}
	seenQualified := map[string]bool{}
	var out []SkillEntry

	for _, src := range sources {
		if src.Dir == "" {
			continue
		}
		ns := strings.TrimSpace(src.Namespace)
		provenance := strings.TrimSpace(src.Source)
		if provenance == "" {
			if ns != "" {
				provenance = ns
			} else {
				provenance = "local"
			}
		}
		dirUntrusted, boundary := isUntrustedExtensionDir(src.Dir, home)
		untrusted := dirUntrusted || ns != "" || strings.EqualFold(provenance, "repo")
		dirReal, ok := resolveExtensionDir(src.Dir, untrusted, boundary)
		if !ok {
			continue
		}
		entries, err := os.ReadDir(src.Dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if !e.IsDir() && e.Type()&os.ModeSymlink == 0 {
				continue
			}
			md, ok := resolveSafeSkillMD(src.Dir, e.Name(), untrusted, dirReal, home)
			if !ok {
				continue
			}
			absPath := md
			if a, err := filepath.Abs(md); err == nil {
				absPath = a
			}
			lowName := strings.ToLower(e.Name())
			if ns == "" {
				if seenShort[lowName] {
					continue
				}
				seenShort[lowName] = true
			} else {
				qkey := strings.ToLower(ns) + ":" + lowName
				if seenQualified[qkey] {
					continue
				}
				seenQualified[qkey] = true
				if !seenShort[lowName] {
					seenShort[lowName] = true
				}
			}
			out = append(out, SkillEntry{
				Name:        e.Name(),
				Namespace:   ns,
				Description: skillDescription(absPath),
				Path:        absPath,
				Source:      provenance,
			})
		}
	}

	return out
}

// SkillMatch is one ranked completion match returned by SkillIndex.Search.
type SkillMatch struct {
	Entry SkillEntry
	Token string // "/skill" or "/plugin:skill"
	Score int
}

// ResolvedSkill is a skill explicitly referenced by a `/name` or `/plugin:name`
// token inside a user prompt.
type ResolvedSkill struct {
	Token string // raw token as written in the prompt
	Entry SkillEntry
}

type indexedSkill struct {
	entry        SkillEntry
	lowName      string
	lowNamespace string
	lowQualified string // "namespace:name" when Namespace != ""
	lowDesc      string
	nameMask     uint64
	qualMask     uint64
	descMask     uint64
	ownsShort    bool
}

// SkillIndex provides fast, allocation-light completion matching and prompt
// skill resolution over discovered SKILL.md skills (TUI-20, PERF-10).
type SkillIndex struct {
	items       []indexedSkill
	byShort     map[string]SkillEntry
	byQualified map[string]SkillEntry
}

// NewSkillIndex builds an indexed skill lookup table from entries. Earlier
// entries take precedence for short-name collisions.
func NewSkillIndex(entries []SkillEntry) *SkillIndex {
	idx := &SkillIndex{
		items:       make([]indexedSkill, 0, len(entries)),
		byShort:     make(map[string]SkillEntry, len(entries)),
		byQualified: make(map[string]SkillEntry, len(entries)),
	}
	for _, e := range entries {
		if e.Name == "" {
			continue
		}
		lowName := strings.ToLower(e.Name)
		lowNS := strings.ToLower(e.Namespace)
		lowQual := ""
		if lowNS != "" {
			lowQual = lowNS + ":" + lowName
			if _, exists := idx.byQualified[lowQual]; exists {
				continue
			}
			idx.byQualified[lowQual] = e
		}
		ownsShort := false
		if _, exists := idx.byShort[lowName]; !exists {
			idx.byShort[lowName] = e
			ownsShort = true
		} else if lowNS == "" {
			// Duplicate standalone skill shadowed by an earlier entry.
			continue
		}
		lowDesc := strings.ToLower(e.Description)
		idx.items = append(idx.items, indexedSkill{
			entry:        e,
			lowName:      lowName,
			lowNamespace: lowNS,
			lowQualified: lowQual,
			lowDesc:      lowDesc,
			nameMask:     asciiCharMask(lowName),
			qualMask:     asciiCharMask(lowQual),
			descMask:     asciiCharMask(lowDesc),
			ownsShort:    ownsShort,
		})
	}
	return idx
}

// NewSkillIndexFromSkills adapts a plain []Skill slice (from DiscoverSkills)
// into a SkillIndex.
func NewSkillIndexFromSkills(skills []Skill) *SkillIndex {
	entries := make([]SkillEntry, 0, len(skills))
	for _, s := range skills {
		entries = append(entries, SkillEntry{
			Name:        s.Name,
			Description: s.Description,
			Path:        s.Path,
			Source:      "skill",
		})
	}
	return NewSkillIndex(entries)
}

// Len returns the number of indexed skill entries.
func (idx *SkillIndex) Len() int {
	if idx == nil {
		return 0
	}
	return len(idx.items)
}

// Entries returns a copy of all indexed skills.
func (idx *SkillIndex) Entries() []SkillEntry {
	if idx == nil || len(idx.items) == 0 {
		return nil
	}
	out := make([]SkillEntry, len(idx.items))
	for i, it := range idx.items {
		out[i] = it.entry
	}
	return out
}

// Lookup resolves a single skill token such as "/design-craft", "design-craft",
// "/fledgeling:design-craft", or "fledgeling:design-craft".
func (idx *SkillIndex) Lookup(token string) (SkillEntry, bool) {
	if idx == nil {
		return SkillEntry{}, false
	}
	key := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(token), "/"))
	if key == "" {
		return SkillEntry{}, false
	}
	if strings.Contains(key, ":") {
		e, ok := idx.byQualified[key]
		return e, ok
	}
	e, ok := idx.byShort[key]
	return e, ok
}

// Search returns skills matching prefix (with or without a leading "/"),
// ranked by match quality. When limit > 0, at most limit results are returned.
//
// Queries containing ":" match plugin-namespaced skills ("/plugin:skill").
// Queries without ":" match short names, plugin namespaces, and descriptions;
// shadowed plugin skills are emitted under their qualified "/plugin:skill" form
// so every installed skill stays reachable.
func (idx *SkillIndex) Search(prefix string, limit int) []SkillMatch {
	if idx == nil || len(idx.items) == 0 {
		return nil
	}
	q := strings.ToLower(strings.TrimPrefix(prefix, "/"))
	if q == "" {
		n := len(idx.items)
		if limit > 0 && limit < n {
			n = limit
		}
		out := make([]SkillMatch, 0, n)
		for i := 0; i < n; i++ {
			it := idx.items[i]
			tok := it.entry.ShortToken()
			if !it.ownsShort && it.entry.Namespace != "" {
				tok = it.entry.QualifiedToken()
			}
			out = append(out, SkillMatch{
				Entry: it.entry,
				Token: tok,
				Score: 100,
			})
		}
		return out
	}

	qMask := asciiCharMask(q)
	hasColon := strings.Contains(q, ":")
	matches := make([]SkillMatch, 0, minInt(len(idx.items), 32))

	for i := range idx.items {
		it := &idx.items[i]
		if hasColon {
			if it.lowQualified == "" || (it.qualMask&qMask) != qMask {
				continue
			}
			if score, ok := scoreLower(q, it.lowQualified); ok {
				matches = append(matches, SkillMatch{
					Entry: it.entry,
					Token: it.entry.QualifiedToken(),
					Score: score + 50,
				})
			}
			continue
		}

		bestScore := -1 << 30
		bestToken := ""
		matched := false

		// 1. Short name match.
		if (it.nameMask & qMask) == qMask {
			if score, ok := scoreLower(q, it.lowName); ok {
				tok := it.entry.ShortToken()
				bonus := 80
				if !it.ownsShort && it.entry.Namespace != "" {
					tok = it.entry.QualifiedToken()
					bonus = 40
				}
				bestScore = score + bonus
				bestToken = tok
				matched = true
			}
		}

		// 2. Qualified "namespace:name" match (lets "/fledg" find "/fledgeling:design-craft").
		if it.lowQualified != "" && (it.qualMask&qMask) == qMask {
			if score, ok := scoreLower(q, it.lowQualified); ok {
				qualScore := score + 30
				if strings.HasPrefix(it.lowNamespace, q) {
					qualScore += 60
				}
				if !matched || qualScore > bestScore {
					bestScore = qualScore
					bestToken = it.entry.QualifiedToken()
					matched = true
				}
			}
		}

		// 3. Description substring fallback (lower rank than name/namespace matches).
		if !matched && it.lowDesc != "" && (it.descMask&qMask) == qMask {
			if strings.Contains(it.lowDesc, q) {
				tok := it.entry.ShortToken()
				if !it.ownsShort && it.entry.Namespace != "" {
					tok = it.entry.QualifiedToken()
				}
				bestScore = 10
				bestToken = tok
				matched = true
			}
		}

		if matched {
			matches = append(matches, SkillMatch{
				Entry: it.entry,
				Token: bestToken,
				Score: bestScore,
			})
		}
	}

	sort.Slice(matches, func(i, j int) bool {
		if matches[i].Score != matches[j].Score {
			return matches[i].Score > matches[j].Score
		}
		return matches[i].Token < matches[j].Token
	})
	if limit > 0 && len(matches) > limit {
		matches = matches[:limit]
	}
	return matches
}

// ResolvePrompt scans prompt for every `/skill` or `/plugin:skill` token at
// start-of-input or immediately after whitespace, resolving each known skill in
// first-appearance order without duplicates (TUI-20). Paths with additional
// slashes (e.g. "/usr/local/bin") and URLs ("https://...") are ignored.
func (idx *SkillIndex) ResolvePrompt(prompt string) []ResolvedSkill {
	if idx == nil || prompt == "" {
		return nil
	}
	var out []ResolvedSkill
	seenPath := map[string]bool{}
	seenKey := map[string]bool{}

	runes := []rune(prompt)
	n := len(runes)
	for i := 0; i < n; i++ {
		if runes[i] != '/' {
			continue
		}
		if i > 0 && !unicode.IsSpace(runes[i-1]) {
			continue
		}
		j := i + 1
		for j < n && !unicode.IsSpace(runes[j]) {
			j++
		}
		raw := string(runes[i:j])
		trimmed := strings.TrimRight(raw, ",.;:!?)]}\"'")
		if len(trimmed) <= 1 {
			continue
		}
		body := trimmed[1:]
		// Reject filesystem paths like /usr/local/bin or //comments.
		if strings.ContainsRune(body, '/') {
			continue
		}
		entry, ok := idx.Lookup(trimmed)
		if !ok {
			continue
		}
		dedupKey := strings.ToLower(entry.Namespace) + ":" + strings.ToLower(entry.Name)
		if (entry.Path != "" && seenPath[entry.Path]) || seenKey[dedupKey] {
			continue
		}
		if entry.Path != "" {
			seenPath[entry.Path] = true
		}
		seenKey[dedupKey] = true
		out = append(out, ResolvedSkill{
			Token: trimmed,
			Entry: entry,
		})
	}
	return out
}

// FormatInvokedSkills renders resolved prompt skills as a structured
// `<invoked_skills>` user-turn block (TUI-20). Every field is neutralised with
// neutraliseSkillField so untrusted workspace skills cannot forge framing tags
// (SEC-3). Placed in the user turn, never the system prompt (CTX-1).
func FormatInvokedSkills(invoked []ResolvedSkill) string {
	if len(invoked) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("<invoked_skills>\n")
	b.WriteString("The user explicitly invoked these skills for this turn. Read each SKILL.md with view_file and follow its instructions:\n")
	for _, rs := range invoked {
		tok := neutraliseSkillField(rs.Token, 120)
		name := neutraliseSkillField(rs.Entry.Name, 80)
		ns := neutraliseSkillField(rs.Entry.Namespace, 80)
		desc := neutraliseSkillField(rs.Entry.Description, 200)
		path := neutraliseSkillField(rs.Entry.Path, 300)
		label := name
		if ns != "" {
			label = ns + ":" + name
		}
		switch {
		case desc != "" && path != "":
			fmt.Fprintf(&b, "- %s (%s) — %s [%s]\n", tok, label, desc, path)
		case path != "":
			fmt.Fprintf(&b, "- %s (%s) [%s]\n", tok, label, path)
		case desc != "":
			fmt.Fprintf(&b, "- %s (%s) — %s\n", tok, label, desc)
		default:
			fmt.Fprintf(&b, "- %s (%s)\n", tok, label)
		}
	}
	b.WriteString("</invoked_skills>")
	return b.String()
}

// PrependInvokedSkills attaches a formatted `<invoked_skills>` user-turn block
// ahead of prompt when invoked is non-empty, leaving the immutable system
// prompt untouched (CTX-1).
func PrependInvokedSkills(prompt string, invoked []ResolvedSkill) string {
	block := FormatInvokedSkills(invoked)
	if block == "" {
		return prompt
	}
	return block + "\n\n" + prompt
}

// asciiCharMask maps ASCII alphanumeric and common delimiter bytes to a 64-bit
// presence mask for single-cycle candidate rejection during fuzzy search.
func asciiCharMask(s string) uint64 {
	var m uint64
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		switch {
		case c >= 'a' && c <= 'z':
			m |= 1 << (c - 'a')
		case c >= '0' && c <= '9':
			m |= 1 << (26 + (c - '0'))
		case c == '-':
			m |= 1 << 36
		case c == '_':
			m |= 1 << 37
		case c == ':':
			m |= 1 << 38
		case c == '.':
			m |= 1 << 39
		case c == '/':
			m |= 1 << 40
		}
	}
	return m
}

// scoreLower scores lowercase query against lowercase candidate using exact,
// prefix, word-boundary, and contiguous-subsequence bonuses with zero heap
// allocations.
func scoreLower(q, cand string) (int, bool) {
	if q == "" {
		return 0, true
	}
	if len(q) > len(cand) {
		return 0, false
	}
	if q == cand {
		return 1000, true
	}
	if strings.HasPrefix(cand, q) {
		return 700 - (len(cand) - len(q)), true
	}
	if idx := strings.Index(cand, q); idx >= 0 {
		score := 450 - idx - (len(cand) - len(q))
		if idx == 0 || isSkillBoundary(cand[idx-1]) {
			score += 80
		}
		return score, true
	}
	// Subsequence match.
	qi := 0
	score := 150
	prev := -2
	for ci := 0; ci < len(cand) && qi < len(q); ci++ {
		if cand[ci] == q[qi] {
			if ci == prev+1 {
				score += 18
			}
			if ci == 0 || isSkillBoundary(cand[ci-1]) {
				score += 28
			}
			prev = ci
			qi++
		}
	}
	if qi != len(q) {
		return 0, false
	}
	score -= len(cand) - len(q)
	return score, true
}

func isSkillBoundary(b byte) bool {
	return b == '/' || b == ':' || b == '-' || b == '_' || b == '.' || b == ' '
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
