package voice

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/fledgeling-co/gravity/internal/errs"
	"github.com/fledgeling-co/gravity/internal/redact"
	"github.com/fledgeling-co/gravity/internal/sandbox"
)

const (
	// DefaultGeminiBaseURL is the default Gemini generateContent API root.
	DefaultGeminiBaseURL = "https://generativelanguage.googleapis.com/v1beta"
	// DefaultTranscriptionModel is the default fast multimodal model for voice.
	DefaultTranscriptionModel = "gemini-2.5-flash"
	// DefaultMaxAudioBytes matches media.max_attachment_mb (20 MiB).
	DefaultMaxAudioBytes int64 = 20 * 1024 * 1024
	// DefaultTranscriptionPrompt instructs Gemini to return clean verbatim text.
	DefaultTranscriptionPrompt = "Transcribe the spoken audio verbatim into plain text. Output only the spoken words with no commentary, timestamps, or markdown formatting."

	maxTranscriptionResponseBytes = 4 * 1024 * 1024
	maxVoiceSymlinkHops           = 40
)

// Backend is a pluggable audio-to-text transcription provider.
type Backend interface {
	Available() error
	Transcribe(ctx context.Context, audioPath string) (string, error)
}

// TranscribeFunc adapts a plain function to Backend (useful for local
// transcriber adapters and offline tests).
type TranscribeFunc func(ctx context.Context, audioPath string) (string, error)

// Available returns nil when the function is non-nil.
func (f TranscribeFunc) Available() error {
	if f == nil {
		return errs.New(errs.ReasonVoiceUnavailable,
			"no voice transcription backend is configured",
			map[string]string{"cause": "missing_backend"})
	}
	return nil
}

// Transcribe invokes f.
func (f TranscribeFunc) Transcribe(ctx context.Context, audioPath string) (string, error) {
	if f == nil {
		return "", errs.New(errs.ReasonVoiceUnavailable,
			"no voice transcription backend is configured",
			map[string]string{"cause": "missing_backend"})
	}
	return f(ctx, audioPath)
}

// GeminiTranscriber transcribes recorded audio via Gemini's generateContent
// endpoint using inline audio data.
type GeminiTranscriber struct {
	APIKey     string
	BaseURL    string           // defaults to DefaultGeminiBaseURL
	Model      string           // defaults to DefaultTranscriptionModel
	HTTPClient *http.Client     // defaults to 60s timeout client
	MaxBytes   int64            // defaults to DefaultMaxAudioBytes
	Home       string           // overrides os.UserHomeDir() for SBX-3 checks
	Redactor   *redact.Redactor // defaults to redact.New()
	Prompt     string           // defaults to DefaultTranscriptionPrompt
}

func (g *GeminiTranscriber) baseURL() string {
	if strings.TrimSpace(g.BaseURL) == "" {
		return DefaultGeminiBaseURL
	}
	return strings.TrimRight(strings.TrimSpace(g.BaseURL), "/")
}

func (g *GeminiTranscriber) modelID() string {
	if strings.TrimSpace(g.Model) == "" {
		return DefaultTranscriptionModel
	}
	return strings.TrimSpace(g.Model)
}

func (g *GeminiTranscriber) maxBytes() int64 {
	if g.MaxBytes <= 0 {
		return DefaultMaxAudioBytes
	}
	return g.MaxBytes
}

func (g *GeminiTranscriber) httpClient() *http.Client {
	noRedirect := func(_ *http.Request, _ []*http.Request) error {
		return http.ErrUseLastResponse
	}
	if g.HTTPClient != nil {
		if g.HTTPClient.CheckRedirect != nil {
			return g.HTTPClient
		}
		cp := *g.HTTPClient
		cp.CheckRedirect = noRedirect
		return &cp
	}
	return &http.Client{
		Timeout:       60 * time.Second,
		CheckRedirect: noRedirect,
	}
}

func (g *GeminiTranscriber) prompt() string {
	if strings.TrimSpace(g.Prompt) == "" {
		return DefaultTranscriptionPrompt
	}
	return g.Prompt
}

func (g *GeminiTranscriber) homeDir() string {
	if strings.TrimSpace(g.Home) != "" {
		return g.Home
	}
	h, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return h
}

func (g *GeminiTranscriber) scrub(s string) string {
	red := g.Redactor
	if red == nil {
		red = redact.New()
	}
	if key := strings.TrimSpace(g.APIKey); key != "" {
		red.AddLiteral(key)
		if len(key) >= 4 {
			s = strings.ReplaceAll(s, key, redact.Mask)
		}
	}
	return sanitizeText(red.Redact(s))
}

// Available verifies that an API key is configured and the endpoint uses HTTPS
// (or loopback HTTP for local testing/proxies).
func (g *GeminiTranscriber) Available() error {
	if strings.TrimSpace(g.APIKey) == "" {
		return errs.New(errs.ReasonVoiceUnavailable,
			"voice transcription requires a Gemini API key (run gty auth login or set GEMINI_API_KEY)",
			map[string]string{"cause": "missing_api_key"})
	}
	if err := validateEndpointURL(g.baseURL()); err != nil {
		return err
	}
	return nil
}

// Transcribe validates audioPath against SBX-3 credential read-denies, size
// caps, and audio magic bytes, sends the audio inline to Gemini's
// generateContent endpoint, and returns secret-redacted, escape-free text.
func (g *GeminiTranscriber) Transcribe(ctx context.Context, audioPath string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := g.Available(); err != nil {
		return "", err
	}
	data, mimeType, err := ReadValidatedAudioFile(audioPath, g.maxBytes(), g.homeDir())
	if err != nil {
		return "", err
	}

	reqBody := struct {
		Contents []struct {
			Role  string `json:"role"`
			Parts []any  `json:"parts"`
		} `json:"contents"`
	}{
		Contents: []struct {
			Role  string `json:"role"`
			Parts []any  `json:"parts"`
		}{
			{
				Role: "user",
				Parts: []any{
					map[string]string{"text": g.prompt()},
					map[string]any{
						"inlineData": map[string]string{
							"mimeType": mimeType,
							"data":     base64.StdEncoding.EncodeToString(data),
						},
					},
				},
			},
		},
	}

	payload, err := json.Marshal(reqBody)
	if err != nil {
		return "", errs.New(errs.ReasonVoiceUnavailable,
			"failed to encode transcription request", nil)
	}

	endpoint := g.baseURL() + "/models/" + url.PathEscape(g.modelID()) + ":generateContent"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return "", errs.New(errs.ReasonVoiceUnavailable,
			fmt.Sprintf("invalid transcription request: %s", g.scrub(err.Error())), nil)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-goog-api-key", strings.TrimSpace(g.APIKey))

	resp, err := g.httpClient().Do(req)
	if err != nil {
		return "", errs.New(errs.ReasonVoiceUnavailable,
			fmt.Sprintf("voice transcription request failed: %s", g.scrub(err.Error())),
			map[string]string{"cause": "network_error"})
	}
	defer func() { _ = resp.Body.Close() }()

	rawResp, rerr := io.ReadAll(io.LimitReader(resp.Body, maxTranscriptionResponseBytes))
	if rerr != nil {
		return "", errs.New(errs.ReasonVoiceUnavailable,
			fmt.Sprintf("failed reading transcription response: %s", g.scrub(rerr.Error())), nil)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		detail := g.extractAPIError(rawResp)
		return "", errs.New(errs.ReasonVoiceUnavailable,
			fmt.Sprintf("voice transcription failed (HTTP %d): %s", resp.StatusCode, detail),
			map[string]string{"httpStatus": strconv.Itoa(resp.StatusCode)})
	}

	var parsed struct {
		Candidates []struct {
			Content struct {
				Parts []struct {
					Text string `json:"text"`
				} `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
	}
	if err := json.Unmarshal(rawResp, &parsed); err != nil {
		return "", errs.New(errs.ReasonVoiceUnavailable,
			fmt.Sprintf("invalid transcription response JSON: %s", g.scrub(err.Error())), nil)
	}

	var parts []string
	if len(parsed.Candidates) > 0 {
		for _, p := range parsed.Candidates[0].Content.Parts {
			if t := strings.TrimSpace(p.Text); t != "" {
				parts = append(parts, t)
			}
		}
	}
	transcript := strings.TrimSpace(g.scrub(strings.Join(parts, " ")))
	if transcript == "" {
		return "", errs.New(errs.ReasonVoiceUnavailable,
			"voice transcription returned no speech text",
			map[string]string{"cause": "empty_transcript"})
	}
	return transcript, nil
}

func (g *GeminiTranscriber) extractAPIError(body []byte) string {
	var envelope struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &envelope) == nil && strings.TrimSpace(envelope.Error.Message) != "" {
		return g.scrub(envelope.Error.Message)
	}
	msg := strings.TrimSpace(g.scrub(string(body)))
	if len(msg) > 200 {
		msg = msg[:200] + "…"
	}
	if msg == "" {
		return "upstream transcription service error"
	}
	return msg
}

func validateEndpointURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return errs.New(errs.ReasonVoiceUnavailable,
			"voice transcription endpoint URL is invalid",
			map[string]string{"cause": "invalid_endpoint"})
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return nil
	case "http":
		host := u.Hostname()
		if strings.EqualFold(host, "localhost") {
			return nil
		}
		if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
			return nil
		}
		return errs.New(errs.ReasonVoiceUnavailable,
			"voice transcription endpoint must use HTTPS (or loopback HTTP)",
			map[string]string{"cause": "insecure_endpoint"})
	default:
		return errs.New(errs.ReasonVoiceUnavailable,
			"voice transcription endpoint must use HTTPS",
			map[string]string{"cause": "insecure_endpoint"})
	}
}

// DetectAudioMIME identifies supported audio containers strictly from magic
// bytes (never by file extension).
func DetectAudioMIME(data []byte) (string, error) {
	switch {
	case len(data) >= 12 && bytes.Equal(data[0:4], []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WAVE")):
		return "audio/wav", nil
	case len(data) >= 4 && bytes.Equal(data[0:4], []byte("fLaC")):
		return "audio/flac", nil
	case len(data) >= 4 && bytes.Equal(data[0:4], []byte("OggS")):
		return "audio/ogg", nil
	case len(data) >= 3 && bytes.Equal(data[0:3], []byte("ID3")):
		return "audio/mpeg", nil
	case isValidMPEGFrameHeader(data):
		return "audio/mpeg", nil
	case len(data) >= 12 && bytes.Equal(data[4:8], []byte("ftyp")):
		return "audio/mp4", nil
	case len(data) >= 4 && bytes.Equal(data[0:4], []byte{0x1a, 0x45, 0xdf, 0xa3}):
		return "audio/webm", nil
	default:
		return "", errs.New(errs.ReasonMediaUnsupported,
			"unsupported audio format; expected WAV, FLAC, OGG, MP3, MP4, or WebM audio", nil)
	}
}

// isValidMPEGFrameHeader validates a 4-byte raw MPEG audio frame sync header,
// rejecting reserved version/layer/bitrate/sample-rate fields, 0xFF 0xFF
// garbage, and UTF-16LE BOM (0xFF 0xFE) text files.
func isValidMPEGFrameHeader(data []byte) bool {
	if len(data) < 4 {
		return false
	}
	b0, b1, b2 := data[0], data[1], data[2]
	if b0 != 0xff || (b1&0xe0) != 0xe0 {
		return false
	}
	// Reject UTF-16LE BOM (0xFF 0xFE) text files.
	if b1 == 0xfe {
		return false
	}
	// Version bits 01 (0x08) are reserved.
	if (b1 & 0x18) == 0x08 {
		return false
	}
	// Layer bits 00 (0x00) are reserved.
	if (b1 & 0x06) == 0x00 {
		return false
	}
	// Bitrate index 1111 (0xf0) is invalid/bad.
	if (b2 & 0xf0) == 0xf0 {
		return false
	}
	// Sampling rate index 11 (0x0c) is reserved.
	if (b2 & 0x0c) == 0x0c {
		return false
	}
	return true
}

// ReadValidatedAudioFile checks SBX-3 credential read-denies (including
// symlinks and broken symlinks), enforces maxBytes, and verifies audio magic
// bytes.
func ReadValidatedAudioFile(audioPath string, maxBytes int64, home string) ([]byte, string, error) {
	if strings.TrimSpace(audioPath) == "" || strings.ContainsRune(audioPath, 0) {
		return nil, "", errs.New(errs.ReasonMediaUnsupported,
			"audio file path is empty or invalid", nil)
	}
	if maxBytes <= 0 {
		maxBytes = DefaultMaxAudioBytes
	}
	if home == "" {
		home, _ = os.UserHomeDir()
	}

	absPath, err := filepath.Abs(expandTilde(strings.TrimSpace(audioPath), home))
	if err != nil {
		return nil, "", errs.New(errs.ReasonMediaUnsupported,
			fmt.Sprintf("cannot resolve audio file path: %s", sanitizeText(err.Error())), nil)
	}
	homes := homeVariants(home)
	resolved, err := validateAudioPathSBX3(absPath, homes)
	if err != nil {
		return nil, "", err
	}

	preInfo, err := os.Stat(resolved)
	if err != nil {
		return nil, "", errs.New(errs.ReasonVoiceUnavailable,
			fmt.Sprintf("cannot stat audio file: %s", sanitizeText(err.Error())), nil)
	}
	if !preInfo.Mode().IsRegular() {
		return nil, "", errs.New(errs.ReasonMediaUnsupported,
			"audio path must be a regular file", nil)
	}

	f, err := os.OpenFile(resolved, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, "", errs.New(errs.ReasonVoiceUnavailable,
			fmt.Sprintf("cannot open audio file: %s", sanitizeText(err.Error())), nil)
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, "", errs.New(errs.ReasonMediaUnsupported,
			"audio path must be a regular file", nil)
	}
	if info.Size() > maxBytes {
		return nil, "", errs.New(errs.ReasonMediaTooLarge,
			fmt.Sprintf("audio file exceeds maximum size (%d bytes > %d bytes)", info.Size(), maxBytes),
			map[string]string{
				"sizeBytes": strconv.FormatInt(info.Size(), 10),
				"maxBytes":  strconv.FormatInt(maxBytes, 10),
			})
	}
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, "", errs.New(errs.ReasonVoiceUnavailable,
			fmt.Sprintf("cannot read audio file: %s", sanitizeText(err.Error())), nil)
	}
	if int64(len(data)) > maxBytes {
		return nil, "", errs.New(errs.ReasonMediaTooLarge,
			fmt.Sprintf("audio file exceeds maximum size (%d bytes)", maxBytes),
			map[string]string{
				"sizeBytes": strconv.FormatInt(int64(len(data)), 10),
				"maxBytes":  strconv.FormatInt(maxBytes, 10),
			})
	}
	mimeType, err := DetectAudioMIME(data)
	if err != nil {
		return nil, "", err
	}
	return data, mimeType, nil
}

func expandTilde(p, home string) string {
	if home == "" {
		return p
	}
	if p == "~" {
		return home
	}
	if strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		return filepath.Join(home, p[2:])
	}
	return p
}

func homeVariants(home string) []string {
	if strings.TrimSpace(home) == "" {
		return nil
	}
	var out []string
	add := func(h string) {
		h = filepath.Clean(h)
		for _, cur := range out {
			if cur == h {
				return
			}
		}
		out = append(out, h)
	}
	add(home)
	if eval, err := filepath.EvalSymlinks(home); err == nil {
		add(eval)
	} else if canon := deepestAncestorEval(home); canon != "" {
		add(canon)
	}
	return out
}

func isDeniedAnyHome(p string, homes []string) bool {
	cleaned := filepath.Clean(p)
	if len(homes) == 0 {
		return sandbox.ReadDenied(cleaned, "")
	}
	for _, h := range homes {
		if sandbox.ReadDenied(cleaned, h) {
			return true
		}
	}
	return false
}

func validateAudioPathSBX3(absPath string, homes []string) (string, error) {
	check := func(p string) error {
		if p != "" && isDeniedAnyHome(p, homes) {
			return errs.New(errs.ReasonPathOutsideWorkspace,
				"audio path is blocked by credential read-deny policy",
				map[string]string{"file": sanitizeText(filepath.Base(absPath))})
		}
		return nil
	}
	if err := check(absPath); err != nil {
		return "", err
	}
	if canon := deepestAncestorEval(absPath); canon != "" {
		if err := check(canon); err != nil {
			return "", err
		}
	}
	if evaled, err := filepath.EvalSymlinks(absPath); err == nil {
		if derr := check(evaled); derr != nil {
			return "", derr
		}
		return evaled, nil
	}

	curr := absPath
	for hop := 0; hop < maxVoiceSymlinkHops; hop++ {
		if err := check(curr); err != nil {
			return "", err
		}
		if canon := deepestAncestorEval(curr); canon != "" {
			if err := check(canon); err != nil {
				return "", err
			}
		}
		next, followed, exists, err := followOneSymlink(curr)
		if err != nil {
			return "", err
		}
		if followed {
			curr = next
			continue
		}
		if !exists {
			return "", errs.New(errs.ReasonVoiceUnavailable,
				fmt.Sprintf("audio file does not exist: %s", sanitizeText(filepath.Base(absPath))), nil)
		}
		if evaled, eerr := filepath.EvalSymlinks(curr); eerr == nil {
			if derr := check(evaled); derr != nil {
				return "", derr
			}
			return evaled, nil
		}
		return curr, nil
	}
	return "", errs.New(errs.ReasonPathOutsideWorkspace,
		"audio path contains too many symlink redirects", nil)
}

func followOneSymlink(absPath string) (string, bool, bool, error) {
	cleaned := filepath.Clean(absPath)
	vol := filepath.VolumeName(cleaned)
	rest := strings.TrimPrefix(strings.TrimPrefix(cleaned, vol), string(filepath.Separator))
	parts := strings.Split(rest, string(filepath.Separator))
	prefix := vol + string(filepath.Separator)
	for i, part := range parts {
		if part == "" {
			continue
		}
		prefix = filepath.Join(prefix, part)
		fi, err := os.Lstat(prefix)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return cleaned, false, false, nil
			}
			return "", false, false, errs.New(errs.ReasonVoiceUnavailable,
				fmt.Sprintf("cannot inspect audio path: %s", sanitizeText(err.Error())), nil)
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			target, err := os.Readlink(prefix)
			if err != nil {
				return "", false, false, errs.New(errs.ReasonPathOutsideWorkspace,
					"cannot read symlink target on audio path", nil)
			}
			if !filepath.IsAbs(target) {
				target = filepath.Join(filepath.Dir(prefix), target)
			}
			joined := filepath.Clean(filepath.Join(append([]string{target}, parts[i+1:]...)...))
			return joined, true, false, nil
		}
	}
	return cleaned, false, true, nil
}

func deepestAncestorEval(absPath string) string {
	cur := filepath.Clean(absPath)
	var suffix []string
	for {
		if eval, err := filepath.EvalSymlinks(cur); err == nil {
			for i := len(suffix) - 1; i >= 0; i-- {
				eval = filepath.Join(eval, suffix[i])
			}
			return eval
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return ""
		}
		suffix = append(suffix, filepath.Base(cur))
		cur = parent
	}
}

// sanitizeText strips ANSI/OSC/CSI escapes, C0/DEL/C1 control characters, and
// Unicode bidi override / invisible format runes (SEC-3), flattening newlines
// to single spaces for safe composer insertion.
func sanitizeText(s string) string {
	stripped := ansi.Strip(s)
	if strings.ContainsRune(stripped, '\x1b') {
		stripped = stripUnclosedEscapes(stripped)
	}
	var b strings.Builder
	b.Grow(len(stripped))
	for _, r := range stripped {
		switch {
		case r == '\n' || r == '\r' || r == '\t' || r == 0x2028 || r == 0x2029:
			b.WriteByte(' ')
		case r < 0x20 || (r >= 0x7f && r <= 0x9f):
			// drop C0, DEL, C1 controls
		case isBidiOrFormatControl(r):
			// drop Unicode bidi overrides / isolates / invisible format controls
		default:
			b.WriteRune(r)
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

func isBidiOrFormatControl(r rune) bool {
	return (r >= 0x202a && r <= 0x202e) || // LRE, RLE, PDF, LRO, RLO
		(r >= 0x2066 && r <= 0x2069) || // LRI, RLI, FSI, PDI
		r == 0x200e || r == 0x200f || // LRM, RLM
		r == 0x061c || // ALM
		r == 0xfeff // BOM
}

func stripUnclosedEscapes(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] != '\x1b' {
			b.WriteByte(s[i])
			continue
		}
		if i+1 < len(s) {
			next := s[i+1]
			if next == ']' || next == 'P' || next == '_' || next == '^' || next == 'X' {
				i += 2
				for i < len(s) && s[i] != '\x07' && s[i] != '\n' {
					if s[i] == '\x1b' && i+1 < len(s) && s[i+1] == '\\' {
						i++
						break
					}
					i++
				}
				continue
			}
			if next == '[' {
				i += 2
				for i < len(s) && (s[i] < 0x40 || s[i] > 0x7e) {
					i++
				}
				continue
			}
			i++
		}
	}
	return b.String()
}
