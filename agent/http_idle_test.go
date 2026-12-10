package agent

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

// A gateway that answers headers then stops emitting bytes used to hang the
// turn until the operator stopped it. The idle guard must surface an error so
// the retry ladder can act.
func TestIdleTimeoutBodyClosesSilentStream(t *testing.T) {
	pr, pw := io.Pipe()
	body := newIdleTimeoutBody(pr, 40*time.Millisecond)
	defer body.Close()

	start := time.Now()
	_, err := io.ReadAll(body)
	if err == nil {
		t.Fatal("a silent stream must end with an error, not hang")
	}
	if !errors.Is(err, errLLMIdleTimeout) {
		t.Fatalf("error must identify the idle timeout, got %v", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("idle timeout fired too late: %s", elapsed)
	}
	_ = pw.Close()
}

// Continuous bytes must keep the stream open well past the idle gap.
func TestIdleTimeoutBodyKeepsActiveStreamOpen(t *testing.T) {
	pr, pw := io.Pipe()
	body := newIdleTimeoutBody(pr, 80*time.Millisecond)
	defer body.Close()
	go func() {
		for i := 0; i < 10; i++ {
			if _, err := pw.Write([]byte("x")); err != nil {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		_ = pw.Close()
	}()
	got, err := io.ReadAll(body)
	if err != nil {
		t.Fatalf("active stream was cut: %v", err)
	}
	if len(got) != 10 {
		t.Fatalf("read %d bytes, want 10", len(got))
	}
}

// Close must release the timer and be safe to call twice.
func TestIdleTimeoutBodyCloseIsIdempotent(t *testing.T) {
	body := newIdleTimeoutBody(io.NopCloser(strings.NewReader("abc")), time.Second)
	if err := body.Close(); err != nil {
		t.Fatal(err)
	}
	if err := body.Close(); err != nil {
		t.Fatal(err)
	}
}

// Remote endpoints get a default guard; local endpoints stay unbounded unless
// the operator opts in (their queuing is normal, not a stall).
func TestLLMIdleTimeoutResolution(t *testing.T) {
	t.Setenv(llmIdleTimeoutEnv, "")
	if got := llmIdleTimeoutFor("https://api.example.com/v1"); got != defaultLLMIdleTimeout {
		t.Fatalf("remote default=%s want %s", got, defaultLLMIdleTimeout)
	}
	if got := llmIdleTimeoutFor("http://127.0.0.1:5000/v1"); got != 0 {
		t.Fatalf("local endpoint must be unbounded, got %s", got)
	}

	t.Setenv(llmIdleTimeoutEnv, "45s")
	if got := llmIdleTimeoutFor("http://127.0.0.1:5000/v1"); got != 45*time.Second {
		t.Fatalf("explicit env must apply to local too, got %s", got)
	}
	if got := llmIdleTimeoutFor("https://api.example.com"); got != 45*time.Second {
		t.Fatalf("explicit env must override remote default, got %s", got)
	}

	t.Setenv(llmIdleTimeoutEnv, "off")
	if got := llmIdleTimeoutFor("https://api.example.com"); got != 0 {
		t.Fatalf("off must disable, got %s", got)
	}

	// A typo falls back to the endpoint default instead of silently disabling.
	t.Setenv(llmIdleTimeoutEnv, "nonsense")
	if got := llmIdleTimeoutFor("https://api.example.com"); got != defaultLLMIdleTimeout {
		t.Fatalf("malformed value should keep the default, got %s", got)
	}
}

// The guard must sit between the provider and the wire, not replace proxy /
// header-timeout behaviour.
func TestIdleTransportWrapsSuccessResponse(t *testing.T) {
	tr := &idleTimeoutTransport{
		base: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("hello"))}, nil
		}),
		timeout: time.Second,
	}
	resp, err := tr.RoundTrip(&http.Request{})
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil || string(body) != "hello" {
		t.Fatalf("body=%q err=%v", body, err)
	}
	if _, ok := resp.Body.(*idleTimeoutBody); !ok {
		t.Fatalf("response body not wrapped: %T", resp.Body)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
