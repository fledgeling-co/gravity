package runtime

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fledgeling-co/gravity/internal/gemapi"
	"github.com/fledgeling-co/gravity/internal/loop"
	"github.com/fledgeling-co/gravity/internal/model"
	"github.com/fledgeling-co/gravity/internal/policy"
)

func TestGemAPIToolsPolicyGated(t *testing.T) {
	for _, name := range []string{"gemini_research", "gemini_generate", "gemini_analyze", "gemini_image", "gemini_files", "gemini_tts"} {
		if v := GateCall(ModeAsk, policy.Policy{}, model.FunctionCall{Name: name}); v != NeedsApproval {
			t.Errorf("%s in ask mode = %v, want NeedsApproval", name, v)
		}
		if v := GateCall(ModePlan, policy.Policy{}, model.FunctionCall{Name: name}); v != Deny {
			t.Errorf("%s in plan mode = %v, want Deny", name, v)
		}
	}
}

func TestExecutorGemAPITools(t *testing.T) {
	pngBytes := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}
	pngB64 := base64.StdEncoding.EncodeToString(pngBytes)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "gemini-2.5-flash-image:generateContent"):
			_, _ = w.Write([]byte(`{"candidates":[{"content":{"parts":[{"text":"A diagram"},{"inlineData":{"mimeType":"image/png","data":"` + pngB64 + `"}}]}}]}`))
		case strings.Contains(r.URL.Path, ":generateContent"):
			_, _ = w.Write([]byte(`{"candidates":[{"content":{"parts":[{"text":"Generated analysis result."}]}}]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/files":
			_, _ = w.Write([]byte(`{"files":[{"name":"files/abc","displayName":"spec.pdf","mimeType":"application/pdf","state":"ACTIVE"}]}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/files/abc":
			_, _ = w.Write([]byte(`{}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	oldBase := gemapi.InteractionsBase
	gemapi.InteractionsBase = srv.URL
	defer func() { gemapi.InteractionsBase = oldBase }()

	ws := t.TempDir()
	_ = os.WriteFile(filepath.Join(ws, "notes.txt"), []byte("architecture notes"), 0o644)
	_ = os.WriteFile(filepath.Join(ws, ".env"), []byte("API_SECRET=topsecret\n"), 0o600)

	l, err := AssembleLoop(ws, nil, "", "", loop.Budget{})
	if err != nil {
		t.Fatal(err)
	}
	l.Exec.GemAPIKey = "test-key"
	l.Exec.SessionDir = t.TempDir()

	// gemini_generate
	res := l.Exec.Execute(context.Background(), model.FunctionCall{Name: "gemini_generate", Args: map[string]any{"prompt": "hi"}})
	if res.IsError || !strings.Contains(res.Output, "Generated analysis result.") {
		t.Fatalf("gemini_generate = %+v", res)
	}

	// gemini_analyze normal file
	res = l.Exec.Execute(context.Background(), model.FunctionCall{Name: "gemini_analyze", Args: map[string]any{"path": "notes.txt", "prompt": "summarize"}})
	if res.IsError || !strings.Contains(res.Output, "Generated analysis result.") {
		t.Fatalf("gemini_analyze = %+v", res)
	}

	// gemini_analyze MUST refuse secret files (WS-6)
	res = l.Exec.Execute(context.Background(), model.FunctionCall{Name: "gemini_analyze", Args: map[string]any{"path": ".env", "prompt": "read"}})
	if !res.IsError || !strings.Contains(res.Output, "secret-bearing") {
		t.Fatalf("gemini_analyze on .env must fail closed (WS-6): %+v", res)
	}

	// gemini_image writes PNG inside SessionDir
	res = l.Exec.Execute(context.Background(), model.FunctionCall{Name: "gemini_image", Args: map[string]any{"prompt": "draw", "name": "out.png"}})
	if res.IsError || !strings.Contains(res.Output, "out.png") {
		t.Fatalf("gemini_image = %+v", res)
	}
	gotImg, err := os.ReadFile(gemapi.MediaOutputPath(l.Exec.SessionDir, "image", "out.png"))
	if err != nil || string(gotImg) != string(pngBytes) {
		t.Fatalf("saved image mismatch: err=%v len=%d", err, len(gotImg))
	}

	// gemini_files list + delete
	res = l.Exec.Execute(context.Background(), model.FunctionCall{Name: "gemini_files", Args: map[string]any{"action": "list"}})
	if res.IsError || !strings.Contains(res.Output, "files/abc") {
		t.Fatalf("gemini_files list = %+v", res)
	}
	res = l.Exec.Execute(context.Background(), model.FunctionCall{Name: "gemini_files", Args: map[string]any{"action": "delete", "name": "files/abc"}})
	if res.IsError || !strings.Contains(res.Output, "deleted") {
		t.Fatalf("gemini_files delete = %+v", res)
	}
}
