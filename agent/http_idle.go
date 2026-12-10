package agent

// Idle timeout for LLM response bodies.
//
// http.Transport.ResponseHeaderTimeout only covers "request written → response
// headers received". Once an SSE endpoint sends its headers, a gateway that
// stops emitting bytes has no upper bound: the call hangs until the operator
// stops the turn (observed as 0-token 240s/735s calls that never error). Closing
// an idle body turns that into an ordinary stream error, so the existing
// per-profile retry ladder can act on it (ADR-0015 removed failover).
//
// Scope: remote endpoints default to 180s; local endpoints stay unbounded
// because a local server may legitimately queue a request for minutes before
// its first token (see responseHeaderTimeoutFor). HARNESS_LLM_IDLE_TIMEOUT
// overrides both: off/0 disables, "90s"/"2m"/bare seconds set the gap.

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// 180s sits far above any legitimate quiet gap (gateways emit SSE comment
	// pings every ~15s, and a model that has begun answering emits deltas), yet
	// still bounds the observed 4–12 minute zero-token hangs. Reasoning models
	// whose gateway sends nothing at all while thinking need a larger value or
	// `off` via the env var.
	defaultLLMIdleTimeout = 180 * time.Second
	llmIdleTimeoutEnv     = "HARNESS_LLM_IDLE_TIMEOUT"
)

var errLLMIdleTimeout = errors.New("LLM 流已空闲超时（长时间未收到任何字节）")

func llmIdleTimeoutFor(baseURL string) time.Duration {
	if raw := strings.TrimSpace(os.Getenv(llmIdleTimeoutEnv)); raw != "" {
		if d, ok := parseLLMIdleTimeout(raw); ok {
			return d
		}
	}
	if IsLocalBaseURL(baseURL) {
		return 0 // local queueing is normal; opt in via the env var if needed
	}
	return defaultLLMIdleTimeout
}

// parseLLMIdleTimeout reports ok=false for malformed input so a typo falls back
// to the endpoint default instead of silently disabling the guard.
func parseLLMIdleTimeout(raw string) (time.Duration, bool) {
	switch strings.ToLower(raw) {
	case "0", "off", "none":
		return 0, true
	}
	if d, err := time.ParseDuration(raw); err == nil && d > 0 {
		return d, true
	}
	if n, err := strconv.Atoi(raw); err == nil && n > 0 {
		return time.Duration(n) * time.Second, true
	}
	return 0, false
}

type idleTimeoutTransport struct {
	base    http.RoundTripper
	timeout time.Duration
}

func (t *idleTimeoutTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.base.RoundTrip(req)
	if err != nil || resp == nil || resp.Body == nil || t.timeout <= 0 {
		return resp, err
	}
	resp.Body = newIdleTimeoutBody(resp.Body, t.timeout)
	return resp, nil
}

// idleTimeoutBody closes the underlying response body when no Read has happened
// for `timeout`. The blocked Read then returns an error and the provider's
// retry path takes over. Close remains safe to call concurrently with expiry.
type idleTimeoutBody struct {
	rc      io.ReadCloser
	timeout time.Duration
	mu      sync.Mutex
	timer   *time.Timer
	closed  bool
	expired bool
}

func newIdleTimeoutBody(rc io.ReadCloser, d time.Duration) *idleTimeoutBody {
	b := &idleTimeoutBody{rc: rc, timeout: d}
	b.timer = time.AfterFunc(d, b.expire)
	return b
}

func (b *idleTimeoutBody) expire() {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.closed = true
	b.expired = true
	b.mu.Unlock()
	_ = b.rc.Close()
}

func (b *idleTimeoutBody) Read(p []byte) (int, error) {
	b.mu.Lock()
	if b.expired {
		b.mu.Unlock()
		return 0, fmt.Errorf("%w（超过 %s）", errLLMIdleTimeout, b.timeout)
	}
	if b.closed {
		b.mu.Unlock()
		return 0, io.ErrClosedPipe
	}
	b.timer.Reset(b.timeout)
	b.mu.Unlock()

	n, err := b.rc.Read(p)
	if err != nil {
		b.mu.Lock()
		b.timer.Stop()
		b.closed = true
		expired := b.expired
		b.mu.Unlock()
		if expired {
			// The close below raced the read: report WHY, not a bare pipe error.
			return n, fmt.Errorf("%w（超过 %s）", errLLMIdleTimeout, b.timeout)
		}
	}
	return n, err
}

func (b *idleTimeoutBody) Close() error {
	b.mu.Lock()
	b.timer.Stop()
	b.closed = true
	b.mu.Unlock()
	return b.rc.Close()
}
