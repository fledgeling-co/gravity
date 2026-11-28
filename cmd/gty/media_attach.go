package main

import (
	"encoding/base64"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/fledgeling-co/gravity/internal/config"
	"github.com/fledgeling-co/gravity/internal/errs"
	"github.com/fledgeling-co/gravity/internal/model"
	"github.com/fledgeling-co/gravity/internal/redact"
	"github.com/fledgeling-co/gravity/internal/tui"
	"github.com/fledgeling-co/gravity/internal/voice"
)

// Compile-time guarantee that *voice.Service satisfies the frozen Wave 3
// contract in internal/tui/contracts.go.
var _ tui.VoiceTranscriber = (*voice.Service)(nil)

// Multimodal attachment payload conversion (PRD MM-1) and opt-in voice service
// construction (PRD TUI-30).
//
// Wave 3 Integration note for internal/model/content.go:
// `model.Part` currently exposes Text, Thought, FunctionCall, FunctionResponse,
// and ThoughtSignature. To transmit InlineMediaData directly through the
// canonical generateContent transport, Wave 3 Integration adds one field to
// `model.Part` in internal/model/content.go:
//
//	InlineData *InlineData `json:"inlineData,omitempty"`
//
// where `InlineData` carries `MIMEType string` (`json:"mimeType"`) and
// `Data string` (`json:"data"`, standard base64). `MultimodalPart` below
// matches that exact Gemini wire JSON schema 1:1.

// InlineMediaData mirrors Gemini's `inlineData` part object for generateContent.
type InlineMediaData struct {
	MIMEType string `json:"mimeType"`
	Data     string `json:"data"`
}

// MultimodalPart represents one Gemini generateContent part carrying either
// text or validated base64-encoded inline image/PDF data.
type MultimodalPart struct {
	Text       string           `json:"text,omitempty"`
	InlineData *InlineMediaData `json:"inlineData,omitempty"`
}

// MediaAttachOptions configures multimodal attachment conversion.
type MediaAttachOptions struct {
	MaxBytes         int64
	Home             string
	WorkspaceRoot    string
	RequireWorkspace bool
}

// MaxAttachmentBytesFromResolver reads `media.max_attachment_mb` from r (or the
// default resolver when r is nil) and returns the positive byte ceiling.
func MaxAttachmentBytesFromResolver(r *config.Resolver) int64 {
	if r == nil {
		r = configResolver()
	}
	raw, err := r.Get("media.max_attachment_mb")
	if err != nil {
		return tui.DefaultMaxAttachmentBytes
	}
	mb, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || mb <= 0 {
		return tui.DefaultMaxAttachmentBytes
	}
	return int64(mb) * 1024 * 1024
}

// VoiceEnabledFromResolver reports whether `voice.enabled` is explicitly "true"
// in r (failing closed to false on any error or other value).
func VoiceEnabledFromResolver(r *config.Resolver) bool {
	if r == nil {
		r = configResolver()
	}
	v, err := r.Get("voice.enabled")
	if err != nil {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(v), "true")
}

// NewVoiceServiceFromConfig constructs Gravity's opt-in tui.VoiceTranscriber
// from resolved settings (respecting CFG-3 repo narrowing so hostile repos can
// never enable voice.enabled=true).
func NewVoiceServiceFromConfig(r *config.Resolver, apiKey, modelID string) *voice.Service {
	enabled := VoiceEnabledFromResolver(r)
	if !enabled {
		return voice.NewService(voice.Config{Enabled: false})
	}
	if strings.TrimSpace(apiKey) == "" {
		apiKey = resolveAPIKey()
	}
	if strings.TrimSpace(modelID) == "" {
		modelID = voice.DefaultTranscriptionModel
	}
	maxBytes := MaxAttachmentBytesFromResolver(r)
	return voice.NewService(voice.Config{
		Enabled:  true,
		Recorder: voice.NewRecorder(voice.RecorderConfig{}),
		Backend: &voice.GeminiTranscriber{
			APIKey:   apiKey,
			BaseURL:  voiceBaseURL(),
			Model:    modelID,
			MaxBytes: maxBytes,
			Redactor: redact.New(),
		},
	})
}

// voiceBaseURL honours GRAVITY_API_HOST when set (matching apiHost() in
// auth.go), appending /v1beta when the override specifies only an origin or
// unversioned prefix.
func voiceBaseURL() string {
	if strings.TrimSpace(os.Getenv("GRAVITY_API_HOST")) == "" {
		return ""
	}
	host := strings.TrimRight(strings.TrimSpace(apiHost()), "/")
	if host == "" {
		return ""
	}
	if u, err := url.Parse(host); err == nil {
		p := strings.TrimRight(u.Path, "/")
		if strings.HasSuffix(p, "/v1beta") || strings.HasSuffix(p, "/v1") || strings.HasSuffix(p, "/v1alpha") {
			return host
		}
	}
	return host + "/v1beta"
}

// BuildMultimodalParts re-validates every MediaAttachment (SBX-3 credential
// read-deny + symlink resolution on path-backed files, size ceiling against
// media.max_attachment_mb, and magic-byte verification) and returns Gemini
// generateContent parts containing the prompt text plus base64 inlineData.
func BuildMultimodalParts(prompt string, attachments []tui.MediaAttachment, opts MediaAttachOptions) ([]MultimodalPart, error) {
	maxBytes := opts.MaxBytes
	if maxBytes <= 0 {
		maxBytes = tui.DefaultMaxAttachmentBytes
	}
	cfg := tui.MediaPasteConfig{
		MaxBytes:         maxBytes,
		Home:             opts.Home,
		WorkspaceRoot:    opts.WorkspaceRoot,
		RequireWorkspace: opts.RequireWorkspace,
	}

	parts := make([]MultimodalPart, 0, len(attachments)+1)
	if prompt != "" {
		parts = append(parts, MultimodalPart{Text: prompt})
	}

	for _, att := range attachments {
		var (
			raw  []byte
			meta tui.MediaMeta
			err  error
		)
		switch {
		case len(att.Data) > 0:
			if int64(len(att.Data)) > maxBytes {
				return nil, errs.New(errs.ReasonMediaTooLarge,
					fmt.Sprintf("attachment %s exceeds maximum size of %d bytes", att.ID, maxBytes),
					map[string]string{
						"sizeBytes": strconv.Itoa(len(att.Data)),
						"maxBytes":  strconv.FormatInt(maxBytes, 10),
					})
			}
			meta, err = tui.InspectMediaBytes(att.Data, att.Path)
			if err != nil {
				return nil, err
			}
			raw = att.Data
		case strings.TrimSpace(att.Path) != "":
			_, raw, meta, err = tui.ReadValidatedMediaFile(att.Path, cfg)
			if err != nil {
				return nil, err
			}
		default:
			return nil, errs.New(errs.ReasonMediaUnsupported,
				fmt.Sprintf("attachment %s has neither inline bytes nor a local path", att.ID), nil)
		}

		if att.MIMEType != "" && att.MIMEType != meta.MIMEType {
			return nil, errs.New(errs.ReasonMediaUnsupported,
				fmt.Sprintf("attachment %s MIME type %q does not match verified content %q", att.ID, att.MIMEType, meta.MIMEType),
				map[string]string{"declaredMime": att.MIMEType, "detectedMime": meta.MIMEType})
		}

		parts = append(parts, MultimodalPart{
			InlineData: &InlineMediaData{
				MIMEType: meta.MIMEType,
				Data:     base64.StdEncoding.EncodeToString(raw),
			},
		})
	}
	return parts, nil
}

// BuildModelParts validates attachments and converts them directly into
// canonical model.Part values carrying Gemini `inlineData` payloads (MM-1).
// When includePrompt is false, only the inlineData attachment parts are
// returned (for Loop.PendingUserParts alongside `<user_request>`).
func BuildModelParts(prompt string, attachments []tui.MediaAttachment, opts MediaAttachOptions) ([]model.Part, error) {
	mp, err := BuildMultimodalParts(prompt, attachments, opts)
	if err != nil {
		return nil, err
	}
	out := make([]model.Part, 0, len(mp))
	for _, p := range mp {
		var inl *model.InlineData
		if p.InlineData != nil {
			inl = &model.InlineData{
				MIMEType: p.InlineData.MIMEType,
				Data:     p.InlineData.Data,
			}
		}
		out = append(out, model.Part{
			Text:       p.Text,
			InlineData: inl,
		})
	}
	return out, nil
}

// BuildModelPartsWithAttachmentSummary converts a prompt and verified
// MultimodalParts into []model.Part for callers using the pre-integration
// model.Part struct (before internal/model/content.go gains InlineData).
// It never leaks raw paths or secrets; once model.Part.InlineData is wired in
// Wave 3 Integration, callers pass MultimodalPart inlineData directly.
func BuildModelPartsWithAttachmentSummary(prompt string, parts []MultimodalPart) []model.Part {
	out := make([]model.Part, 0, len(parts))
	if prompt != "" {
		out = append(out, model.Part{Text: prompt})
	}
	idx := 0
	for _, p := range parts {
		if p.InlineData == nil {
			continue
		}
		idx++
		out = append(out, model.Part{
			Text: fmt.Sprintf("[attached_media index=%d mime=%s base64_bytes=%d]", idx, p.InlineData.MIMEType, len(p.InlineData.Data)),
		})
	}
	return out
}
