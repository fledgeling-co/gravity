"""A scripted fake of the Gemini streamGenerateContent endpoint, for driving the
real gty binary through every TUI state without a live model.

Each scenario gives a list of model responses, served in request order. A
response is a list of events:

  {"text": "...", "delay": 0.05}            one streamed text chunk
  {"call": {"name": "...", "args": {...}}}  a function call (the first call in a
                                            response carries a thought signature,
                                            as real Gemini does)
  {"usage": {"in": 1200, "out": 300, "cached": 0}}
  {"error": 503, "body": {...}}             reply with an HTTP error instead
  {"sleep": 2.0}                            pause before the next event

Requests are recorded so a scenario can assert what was sent.
"""

import json
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer


class FakeModel:
    def __init__(self, responses):
        self.responses = responses
        self.requests = []
        self.lock = threading.Lock()
        model = self

        class Handler(BaseHTTPRequestHandler):
            def log_message(self, *a):
                pass

            def do_POST(self):
                body = self.rfile.read(int(self.headers.get("Content-Length", 0)))
                with model.lock:
                    idx = len(model.requests)
                    model.requests.append(body)
                events = model.responses[idx] if idx < len(model.responses) else [{"text": "done"}]
                for ev in events:
                    if "error" in ev:
                        payload = json.dumps(ev.get("body", {"error": {"code": ev["error"], "message": "error"}})).encode()
                        self.send_response(ev["error"])
                        self.send_header("Content-Type", "application/json")
                        self.send_header("Content-Length", str(len(payload)))
                        self.end_headers()
                        self.wfile.write(payload)
                        return
                self.send_response(200)
                self.send_header("Content-Type", "text/event-stream")
                self.end_headers()
                first_call = True
                last_idx = max((i for i, ev in enumerate(events) if "sleep" not in ev), default=-1)
                for i, ev in enumerate(events):
                    if "sleep" in ev:
                        time.sleep(ev["sleep"])
                        continue
                    if "delay" in ev:
                        time.sleep(ev["delay"])
                    part = None
                    usage = None
                    if "text" in ev:
                        part = {"text": ev["text"]}
                    elif "call" in ev:
                        part = {"functionCall": ev["call"]}
                        if first_call:
                            part["thoughtSignature"] = "sig-" + ev["call"]["name"]
                            first_call = False
                    elif "usage" in ev:
                        u = ev["usage"]
                        usage = {"promptTokenCount": u.get("in", 0), "candidatesTokenCount": u.get("out", 0),
                                 "cachedContentTokenCount": u.get("cached", 0)}
                    cand = {"content": {"role": "model", "parts": [part] if part else []}}
                    if i == last_idx:
                        reason = ev.get("finish_reason", "STOP")
                        if reason:
                            cand["finishReason"] = reason
                    resp = {"candidates": [cand]}
                    if usage:
                        resp["usageMetadata"] = usage
                    self.wfile.write(b"data: " + json.dumps(resp).encode() + b"\n\n")
                    self.wfile.flush()

        self.server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self.url = "http://127.0.0.1:%d" % self.server.server_address[1]
        threading.Thread(target=self.server.serve_forever, daemon=True).start()

    def close(self):
        self.server.shutdown()
