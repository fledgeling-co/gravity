package acp

import "testing"

func TestDecode(t *testing.T) {
	r, err := Decode([]byte(`{"jsonrpc":"2.0","id":1,"method":"session/prompt","params":{"text":"hi"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if r.Method != "session/prompt" {
		t.Errorf("method = %q", r.Method)
	}
	if r.ID.(float64) != 1 {
		t.Errorf("id = %v", r.ID)
	}
}

func TestSupported(t *testing.T) {
	for _, m := range []string{"initialize", "session/new", "session/prompt", "session/cancel"} {
		if !Supported(m) {
			t.Errorf("%s should be supported", m)
		}
	}
	if Supported("session/teleport") {
		t.Error("unknown method supported")
	}
}

func TestResponses(t *testing.T) {
	ok := NewResponse(1, map[string]any{"ok": true})
	b, err := ok.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if string(b) == "" {
		t.Error("empty encode")
	}
	e := NewError(2, CodeMethodNotFound, "no such method")
	if e.Error == nil || e.Error.Code != CodeMethodNotFound {
		t.Errorf("error response = %+v", e)
	}
	if e.Result != nil {
		t.Error("an error response has no result")
	}
}
