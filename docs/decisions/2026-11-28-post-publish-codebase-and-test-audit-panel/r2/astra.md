🫥 VERDICT: A  
CONFIDENCE: high

### Changed from round one

Did not vote in round one

### Why

Gravity accepts a fractional repository budget as stricter than a positive user cap, then truncates turn and token limits to integers, where zero disables enforcement (`internal/config/config.go:165–171,207–212,244`, `cmd/gty/runconfig.go:94–98`, `internal/loop/loop.go:53–59`). That makes A the first priority before paid testing, because the check before every model call can silently lose the limit the operator set (`internal/runtime/loop.go:297–304`). A also covers a confidentiality gap: `view_file` decides whether to redact using only the requested filename, while `grep_search` checks the resolved target as well (`internal/runtime/executor.go:289–302,439–456`). B comes next because a stream ending without a finish reason can still produce `Done` when the verification gate passes (`internal/runtime/loop.go:554–573,399–403`).