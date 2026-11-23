package gemapi

import (
	"strings"
	"testing"
)

// GAPI-1: native tools always register; media tools only when available.
func TestRegistered(t *testing.T) {
	base := Registered(false, false)
	if len(base) != len(nativeTools) {
		t.Errorf("default registry = %d, want %d native tools", len(base), len(nativeTools))
	}
	for _, tl := range base {
		if !tl.Native {
			t.Errorf("%s registered by default but is not native", tl.Name)
		}
	}
	withCLI := Registered(true, false)
	if len(withCLI) != len(nativeTools)+len(mediaTools) {
		t.Errorf("with CLI = %d, want native+media", len(withCLI))
	}
	withFlag := Registered(false, true)
	if len(withFlag) != len(nativeTools)+len(mediaTools) {
		t.Error("--enable-media-tools should register media tools")
	}
}

// GAPI-2: slash commands map to tools.
func TestBySlash(t *testing.T) {
	for _, cmd := range []string{"/image", "/research", "/tts", "/analyze"} {
		if _, ok := BySlash(cmd); !ok {
			t.Errorf("%s should resolve to a tool", cmd)
		}
	}
	if _, ok := BySlash("/nope"); ok {
		t.Error("unknown slash should not resolve")
	}
}

// GAPI-5: media output lands under the session directory.
func TestMediaOutputPath(t *testing.T) {
	p := MediaOutputPath("/s/1", "image", "out.png")
	if !strings.HasPrefix(p, "/s/1/") || !strings.HasSuffix(p, "out.png") {
		t.Errorf("media path = %q", p)
	}
}
