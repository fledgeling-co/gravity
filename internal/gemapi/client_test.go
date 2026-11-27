package gemapi

import (
	"context"
	"encoding/base64"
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
