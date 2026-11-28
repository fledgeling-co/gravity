// Package voice implements Gravity's strictly opt-in push-to-talk audio
// dictation and transcription pipeline (PRD TUI-30).
//
// Security and privacy invariants:
//   - Disabled by default (`voice.enabled=false`). When disabled, every method
//     fails closed with AIP-193 VOICE_UNAVAILABLE without touching the
//     microphone, probing audio devices, spawning processes, or making network
//     requests.
//   - Push-to-talk capture spawns local audio tools (`rec`/`sox`/`ffmpeg`/
//     `arecord`) in an isolated process group (`Setpgid: true`), strips API keys
//     from the child environment, writes to a private 0700/0600 temp WAV, and
//     guarantees cleanup on stop, cancel, or error (zero orphans, PERF-3).
//   - Transcriptions and upstream errors pass through internal/redact and
//     terminal escape stripping (SEC-2, SEC-3).
package voice

import (
	"context"
	"sync"

	"github.com/fledgeling-co/gravity/internal/errs"
	"github.com/fledgeling-co/gravity/internal/redact"
)

// Config configures the opt-in voice Service.
type Config struct {
	// Enabled MUST be explicitly set to true (from config key `voice.enabled`).
	// Zero value (false) fails closed with VOICE_UNAVAILABLE.
	Enabled bool
	// Recorder handles push-to-talk audio capture. If nil, NewRecorder(RecorderConfig{})
	// is created lazily when Enabled is true.
	Recorder *Recorder
	// Backend transcribes captured audio files (e.g. *GeminiTranscriber or
	// TranscribeFunc). Required when Enabled is true.
	Backend Backend
}

// Service orchestrates opt-in push-to-talk recording and transcription and
// satisfies internal/tui.VoiceTranscriber.
type Service struct {
	mu       sync.RWMutex
	enabled  bool
	recorder *Recorder
	backend  Backend
}

// NewService constructs a Service. Construction NEVER probes microphones,
// spawns subprocesses, or initiates network calls.
func NewService(cfg Config) *Service {
	rec := cfg.Recorder
	if rec == nil && cfg.Enabled {
		rec = NewRecorder(RecorderConfig{})
	}
	return &Service{
		enabled:  cfg.Enabled,
		recorder: rec,
		backend:  cfg.Backend,
	}
}

// Enabled reports whether voice dictation has been explicitly opted into.
func (s *Service) Enabled() bool {
	if s == nil {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.enabled
}

// Recording reports whether push-to-talk capture is currently active.
func (s *Service) Recording() bool {
	if s == nil {
		return false
	}
	s.mu.RLock()
	enabled := s.enabled
	rec := s.recorder
	s.mu.RUnlock()
	if !enabled || rec == nil {
		return false
	}
	return rec.Recording()
}

// Available reports whether voice dictation is opted in and both its
// transcription backend and capture tool are ready. Never opens a microphone
// or spawns a process.
func (s *Service) Available() error {
	if s == nil {
		return voiceDisabledErr()
	}
	s.mu.RLock()
	enabled := s.enabled
	rec := s.recorder
	backend := s.backend
	s.mu.RUnlock()

	if !enabled {
		return voiceDisabledErr()
	}
	if backend == nil {
		return errs.New(errs.ReasonVoiceUnavailable,
			"no voice transcription backend is configured",
			map[string]string{"cause": "missing_backend"})
	}
	if err := backend.Available(); err != nil {
		return err
	}
	if rec == nil {
		return errs.New(errs.ReasonVoiceUnavailable,
			"no audio recorder is configured",
			map[string]string{"cause": "missing_recorder"})
	}
	return rec.Available()
}

// Start begins push-to-talk recording. Strictly fails closed with
// VOICE_UNAVAILABLE when voice.enabled is false.
func (s *Service) Start(ctx context.Context) error {
	if err := s.Available(); err != nil {
		return err
	}
	s.mu.RLock()
	rec := s.recorder
	s.mu.RUnlock()
	return rec.Start(ctx)
}

// StopAndTranscribe stops the active push-to-talk recording, transcribes the
// captured WAV via the configured backend, and guarantees temporary WAV
// deletion via defer whether transcription succeeds or fails.
func (s *Service) StopAndTranscribe(ctx context.Context) (string, error) {
	if s == nil {
		return "", voiceDisabledErr()
	}
	s.mu.RLock()
	enabled := s.enabled
	rec := s.recorder
	backend := s.backend
	s.mu.RUnlock()

	if !enabled {
		return "", voiceDisabledErr()
	}
	if rec == nil {
		return "", errs.New(errs.ReasonVoiceUnavailable,
			"no audio recorder is configured",
			map[string]string{"cause": "missing_recorder"})
	}
	if backend == nil {
		rec.Cancel()
		return "", errs.New(errs.ReasonVoiceUnavailable,
			"no voice transcription backend is configured",
			map[string]string{"cause": "missing_backend"})
	}

	wavPath, cleanup, err := rec.Stop()
	if err != nil {
		return "", err
	}
	defer cleanup()

	text, err := backend.Transcribe(ctx, wavPath)
	if err != nil {
		return "", err
	}
	return sanitizeText(redact.Redact(text)), nil
}

// Cancel stops any active push-to-talk recording and deletes temporary audio
// files immediately. Safe to call when disabled or idle.
func (s *Service) Cancel() {
	if s == nil {
		return
	}
	s.mu.RLock()
	rec := s.recorder
	s.mu.RUnlock()
	if rec != nil {
		rec.Cancel()
	}
}

// Transcribe transcribes an existing audio file, strictly gated on
// voice.enabled=true. Satisfies internal/tui.VoiceTranscriber.
func (s *Service) Transcribe(ctx context.Context, audioPath string) (string, error) {
	if s == nil {
		return "", voiceDisabledErr()
	}
	s.mu.RLock()
	enabled := s.enabled
	backend := s.backend
	s.mu.RUnlock()

	if !enabled {
		return "", voiceDisabledErr()
	}
	if backend == nil {
		return "", errs.New(errs.ReasonVoiceUnavailable,
			"no voice transcription backend is configured",
			map[string]string{"cause": "missing_backend"})
	}
	text, err := backend.Transcribe(ctx, audioPath)
	if err != nil {
		return "", err
	}
	return sanitizeText(redact.Redact(text)), nil
}

func voiceDisabledErr() *errs.Error {
	return errs.New(errs.ReasonVoiceUnavailable,
		"voice dictation is disabled by default; set voice.enabled=true to opt in",
		map[string]string{"setting": "voice.enabled"})
}
