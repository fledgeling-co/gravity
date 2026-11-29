package gemapi

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestNativeClientMethods(t *testing.T) {
	img := []byte("PNGDATA")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-goog-api-key") != "k" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		switch {
		case strings.HasSuffix(r.URL.Path, DefaultImageModel+":generateContent"):
			_, _ = w.Write([]byte(`{"candidates":[{"content":{"parts":[{"text":"cap"},{"inlineData":{"mimeType":"image/png","data":"` + base64.StdEncoding.EncodeToString(img) + `"}}]}}]}`))
		case strings.HasSuffix(r.URL.Path, ":generateContent"):
			_, _ = w.Write([]byte(`{"candidates":[{"content":{"parts":[{"text":"ok text"}]}}]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/files":
			_, _ = w.Write([]byte(`{"files":[{"name":"files/1","displayName":"a.txt","mimeType":"text/plain","state":"ACTIVE"}]}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/files/1":
			_, _ = w.Write([]byte(`{}`))
		case r.Method == http.MethodGet && r.URL.Path == "/environments":
			_, _ = w.Write([]byte(`{"environments":[{"name":"environments/e1"}]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/interactions/int-9:cancel":
			_, _ = w.Write([]byte(`{"id":"int-9","status":"cancelled"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	old := InteractionsBase
	InteractionsBase = srv.URL
	defer func() { InteractionsBase = old }()

	ctx := context.Background()
	out, err := Generate(ctx, srv.Client(), "k", "", "hello")
	if err != nil || out != "ok text" {
		t.Fatalf("Generate = %q, err=%v", out, err)
	}
	out, err = Analyze(ctx, srv.Client(), "k", "", "describe", "a.txt", []byte("body"))
	if err != nil || out != "ok text" {
		t.Fatalf("Analyze = %q, err=%v", out, err)
	}
	raw, mt, capText, err := GenerateImage(ctx, srv.Client(), "k", "", "draw")
	if err != nil || string(raw) != string(img) || mt != "image/png" || capText != "cap" {
		t.Fatalf("GenerateImage = %q %q %q err=%v", raw, mt, capText, err)
	}
	files, err := ListFiles(ctx, srv.Client(), "k")
	if err != nil || len(files) != 1 || files[0].Name != "files/1" {
		t.Fatalf("ListFiles = %+v err=%v", files, err)
	}
	if err := DeleteFile(ctx, srv.Client(), "k", "files/1"); err != nil {
		t.Fatalf("DeleteFile: %v", err)
	}
	agentOut, err := AgentCall(ctx, srv.Client(), "k", http.MethodGet, ResourceEnvironment, "", "")
	if err != nil || !strings.Contains(agentOut, "environments/e1") {
		t.Fatalf("AgentCall = %q err=%v", agentOut, err)
	}
	cancelOut, err := CancelInteraction(ctx, srv.Client(), "k", "int-9")
	if err != nil || !strings.Contains(cancelOut, "cancelled") {
		t.Fatalf("CancelInteraction = %q err=%v", cancelOut, err)
	}
}

func TestClientRetriesTransient503(t *testing.T) {
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if attempts.Add(1) < 3 {
			http.Error(w, `{"error":{"code":503,"message":"high demand"}}`, http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte(`{"candidates":[{"content":{"parts":[{"text":"recovered"}]}}]}`))
	}))
	defer srv.Close()

	oldBase := InteractionsBase
	oldRetry := RetryBase
	InteractionsBase = srv.URL
	RetryBase = time.Millisecond
	defer func() {
		InteractionsBase = oldBase
		RetryBase = oldRetry
	}()

	out, err := Generate(context.Background(), srv.Client(), "k", "", "ping")
	if err != nil || out != "recovered" {
		t.Fatalf("Generate = %q, err=%v (attempts=%d)", out, err, attempts.Load())
	}
	if attempts.Load() != 3 {
		t.Fatalf("attempts = %d, want 3", attempts.Load())
	}
}

type errBodyDoer struct{}

func (errBodyDoer) Do(*http.Request) (*http.Response, error) {
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     make(http.Header),
		Body:       io.NopCloser(errReader{err: errors.New("mid-body reset")}),
	}, nil
}

type errReader struct{ err error }

func (e errReader) Read([]byte) (int, error) { return 0, e.err }

// b2-001: URL path builders must reject traversal, slashes, query/fragment, and
// control characters before issuing any authenticated request.
func TestClientRejectsUnsafePathSegments(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	old := InteractionsBase
	InteractionsBase = srv.URL
	defer func() { InteractionsBase = old }()

	badSegs := []string{"..", ".", "../secret", "a/b", "a\\b", "id?x=1", "id#frag", "bad id", "id\x1b"}
	ctx := context.Background()
	for _, seg := range badSegs {
		if err := DeleteFile(ctx, srv.Client(), "k", "files/"+seg); err == nil {
			t.Errorf("DeleteFile accepted unsafe segment %q", seg)
		}
		if _, err := Generate(ctx, srv.Client(), "k", seg, "hi"); err == nil {
			t.Errorf("Generate accepted unsafe model %q", seg)
		}
		if _, _, _, err := GenerateImage(ctx, srv.Client(), "k", seg, "draw"); err == nil {
			t.Errorf("GenerateImage accepted unsafe model %q", seg)
		}
		if _, err := CancelInteraction(ctx, srv.Client(), "k", seg); err == nil {
			t.Errorf("CancelInteraction accepted unsafe id %q", seg)
		}
	}
	if err := DeleteFile(ctx, srv.Client(), "k", "files/"); err == nil {
		t.Error("DeleteFile accepted empty id after files/")
	}
	if hits.Load() != 0 {
		t.Fatalf("unsafe path segments reached server %d times", hits.Load())
	}
}

// b2-002, b2-010, b2-013, b2-017: gemapi blocks HTTP redirects, uses a bounded
// default HTTP client, scrubs FileInfo.SizeBytes, and surfaces io.ReadAll errors.
func TestClientRedirectScrubAndReadError(t *testing.T) {
	if defaultHTTPClient.Timeout <= 0 || defaultHTTPClient.CheckRedirect == nil {
		t.Fatal("defaultHTTPClient must have bounded Timeout and CheckRedirect")
	}

	// 1. Redirect must not be followed (no x-goog-api-key cross-origin leak).
	var stolen atomic.Int32
	evil := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		stolen.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer evil.Close()
	redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, evil.URL+"/steal", http.StatusTemporaryRedirect)
	}))
	defer redir.Close()
	old := InteractionsBase
	InteractionsBase = redir.URL
	defer func() { InteractionsBase = old }()

	if _, err := Generate(context.Background(), nil, "secret-key", "", "hi"); err == nil {
		t.Fatal("redirect response must not succeed")
	}
	if stolen.Load() != 0 {
		t.Fatalf("redirect was followed %d times", stolen.Load())
	}

	// 2. ListFiles scrubs SizeBytes against terminal escape injection (b2-013).
	listSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"files":[{"name":"files/1","displayName":"a","mimeType":"text/plain","sizeBytes":"42\u001b]52;c;eA==\u0007","state":"ACTIVE"}]}`))
	}))
	defer listSrv.Close()
	InteractionsBase = listSrv.URL
	files, err := ListFiles(context.Background(), listSrv.Client(), "k")
	if err != nil || len(files) != 1 {
		t.Fatalf("ListFiles = %+v err=%v", files, err)
	}
	if strings.ContainsRune(files[0].SizeBytes, 0x1b) || strings.ContainsRune(files[0].SizeBytes, 0x07) {
		t.Fatalf("SEC-3 escape survived in SizeBytes: %q", files[0].SizeBytes)
	}

	// 3. Body read error is returned rather than silent truncated success (b2-017).
	if _, err := AgentCall(context.Background(), errBodyDoer{}, "k", http.MethodGet, ResourceEnvironment, "", ""); err == nil || !strings.Contains(err.Error(), "mid-body reset") {
		t.Fatalf("expected body read error from AgentCall, got %v", err)
	}
}
