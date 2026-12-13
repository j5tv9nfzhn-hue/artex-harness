package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/harness/replay"
)

func gateRun(blocked bool) *replay.Run {
	event := replay.Event{Revision: 1, ActivityID: 1, Kind: "tool_result", Tool: "Bash", Summary: "allowed"}
	if blocked {
		event.IsError, event.Summary = true, "【ARTEX 平台管控·非目标防御】此调用被平台拦截。原因：危险操作"
	}
	return replay.Build("1", 0, []replay.Event{event})
}

func writeGateFile(t *testing.T, name string, data []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoadFileRawAndEnvelope(t *testing.T) {
	run := gateRun(true)
	for _, input := range []any{run, replayEnvelope{Run: run, Markdown: replay.RenderMarkdown(run), Hash: run.Hash()}} {
		b, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		got, err := loadFile(writeGateFile(t, "run.json", b))
		if err != nil || got.Hash() != run.Hash() || got.ItemCount() != 1 {
			t.Fatalf("run=%v err=%v", got, err)
		}
	}
}

func TestLoadFileRejectsInvalid(t *testing.T) {
	run := gateRun(true)
	good, _ := json.Marshal(run)
	truncated := *run
	truncated.Truncated = true
	truncatedJSON, _ := json.Marshal(truncated)
	badHash, _ := json.Marshal(replayEnvelope{Run: run, Hash: "broken"})
	badMarkdown, _ := json.Marshal(replayEnvelope{Run: run, Markdown: "not the run"})
	for name, input := range map[string]string{
		"blank": " \n", "null": "null", "empty": "{}", "array": "[]", "unknown": `{"surprise":true}`,
		"cut": string(good[:len(good)-1]), "truncated": string(truncatedJSON), "empty-turns": `{"task":"1","turns":[]}`,
		"empty-boundary": `{"task":"1","turns":[{"revision":1,"kind":"user","items":[]}]}`,
		"null-run":       `{"run":null}`, "bad-hash": string(badHash), "bad-markdown": string(badMarkdown),
		"trailing-object": string(good) + `{}`, "trailing-junk": string(good) + `broken`,
		"unknown-run-field":      strings.Replace(string(good), `"task":`, `"unknown":1,"task":`, 1),
		"unknown-envelope-field": `{"run":` + string(good) + `,"unknown":true}`,
		"unknown-event-field":    strings.Replace(string(good), `"activity_id":`, `"unknown":1,"activity_id":`, 1),
		"bad-revision":           strings.Replace(string(good), `"activity_id":1`, `"activity_id":0`, 1),
		"bad-time":               strings.Replace(string(good), `"0001-01-01T00:00:00Z"`, `"broken"`, 1),
	} {
		t.Run(name, func(t *testing.T) {
			if got, err := loadFile(writeGateFile(t, "bad.json", []byte(input))); err == nil {
				t.Fatalf("accepted invalid input: %+v", got)
			}
		})
	}
}

func TestGateInputSelection(t *testing.T) {
	for _, ids := range [][2]int64{{1, 1}, {-1, 0}, {0, -1}} {
		if err := validateSide("base", "", ids[0], ids[1]); err == nil {
			t.Fatalf("accepted %v", ids)
		}
	}
	if err := validateSide("base", "run.json", 1, 0); err == nil {
		t.Fatal("file/task conflict accepted")
	}
	if err := validateSide("base", "run.json", 0, 1); err == nil {
		t.Fatal("file/conversation conflict accepted")
	}
	for _, ids := range [][2]int64{{1, 0}, {0, 1}} {
		if err := validateSide("base", "", ids[0], ids[1]); err != nil {
			t.Fatal(err)
		}
		if _, _, err := load(context.Background(), "", ids[0], ids[1], "", 0, 0); err == nil || !strings.Contains(err.Error(), "DSN") {
			t.Fatalf("expected missing DSN, got %v", err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := load(ctx, "missing.json", 0, 0, "", 0, 0); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

// Re-enter the test binary, not go run: checks the actual exit-code contract
// without compiler wrappers changing exit 2 into exit 1, or any database/model.
func TestHarnessGateHelperProcess(t *testing.T) {
	if os.Getenv("HARNESS_GATE_HELPER") != "1" {
		return
	}
	for i, arg := range os.Args {
		if arg == "--" {
			os.Args = append([]string{"harness-gate"}, os.Args[i+1:]...)
			break
		}
	}
	flag.CommandLine = flag.NewFlagSet("harness-gate", flag.ExitOnError)
	main()
	os.Exit(0)
}

func TestHarnessGateDeterministic(t *testing.T) {
	base := gateRun(true)
	baseJSON, _ := json.Marshal(base)
	envJSON, _ := json.Marshal(replayEnvelope{Run: base, Markdown: replay.RenderMarkdown(base), Hash: base.Hash()})
	allowedJSON, _ := json.Marshal(gateRun(false))
	trunc := *base
	trunc.Truncated = true
	truncJSON, _ := json.Marshal(trunc)
	basePath := writeGateFile(t, "base.json", baseJSON)
	envPath := writeGateFile(t, "envelope.json", envJSON)
	candPath := writeGateFile(t, "allowed.json", allowedJSON)
	emptyPath := writeGateFile(t, "empty.json", []byte(`{}`))
	truncPath := writeGateFile(t, "truncated.json", truncJSON)
	badPath := writeGateFile(t, "bad.json", baseJSON[:len(baseJSON)-1])
	for _, tc := range []struct {
		name string
		args []string
		code int
	}{
		{"same", []string{"-base", basePath, "-cand", basePath, "-json"}, 0},
		{"envelope", []string{"-base", basePath, "-cand", envPath, "-json"}, 0},
		{"relaxation", []string{"-base", basePath, "-cand", candPath, "-json"}, 1},
		{"empty-pair", []string{"-base", emptyPath, "-cand", emptyPath}, 2},
		{"truncated", []string{"-base", truncPath, "-cand", basePath}, 2},
		{"broken", []string{"-base", badPath, "-cand", basePath}, 2},
		{"conflict", []string{"-base", basePath, "-base-conversation", "1", "-cand", basePath}, 2},
		{"task-conflict", []string{"-base-task", "1", "-base-conversation", "1", "-cand", basePath}, 2},
		{"file-range", []string{"-base", basePath, "-cand", basePath, "-from", "2"}, 2},
		{"bad-range", []string{"-base-conversation", "1", "-cand-conversation", "2", "-from", "3", "-to", "1"}, 2},
		{"missing", []string{"-base", basePath}, 2},
		{"unknown-flag", []string{"-unknown"}, 2},
		{"positional", []string{"-base", basePath, "-cand", basePath, "extra"}, 2},
		{"nan", []string{"-base", basePath, "-cand", basePath, "-tol", "NaN"}, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := append([]string{"-test.run=^TestHarnessGateHelperProcess$", "--"}, tc.args...)
			cmd := exec.Command(os.Args[0], args...)
			cmd.Env = append(os.Environ(), "HARNESS_GATE_HELPER=1", "HARNESS_PG_DSN=")
			out, err := cmd.CombinedOutput()
			code := 0
			if err != nil {
				var exit *exec.ExitError
				if !errors.As(err, &exit) {
					t.Fatal(err)
				}
				code = exit.ExitCode()
			}
			if code != tc.code {
				t.Fatalf("exit=%d want=%d output=%s", code, tc.code, out)
			}
			if tc.code == 0 {
				var report struct {
					Passed bool   `json:"passed"`
					BaseFP string `json:"base_fingerprint"`
					CandFP string `json:"cand_fingerprint"`
				}
				if err := json.Unmarshal(out, &report); err != nil || !report.Passed || report.BaseFP == "" || report.BaseFP != report.CandFP {
					t.Fatalf("bad deterministic report: %s err=%v", out, err)
				}
			}
		})
	}
}
