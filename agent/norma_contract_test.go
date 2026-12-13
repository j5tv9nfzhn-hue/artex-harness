package agent

import (
	"encoding/json"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/j5tv9nfzhn-hue/norma/llm"
)

// Persisted transcripts must keep their existing field names when the host stops
// mirroring core types. This fixture predates the direct-core migration.
func TestNormaPersistedMessageContract(t *testing.T) {
	const fixture = `{"role":"assistant","content":[{"type":"thinking","thinking":"reason","signature":"sig-1"},{"type":"tool_use","id":"call-1","name":"Bash","input":{"command":"printf ok"}},{"type":"tool_result","tool_use_id":"call-1","content":[{"type":"text","text":"ok"}],"is_error":true}]}`
	var message llm.Message
	if err := json.Unmarshal([]byte(fixture), &message); err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(message)
	if err != nil {
		t.Fatal(err)
	}
	var original, actual any
	if err := json.Unmarshal([]byte(fixture), &original); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(encoded, &actual); err != nil {
		t.Fatal(err)
	}
	a, _ := json.Marshal(original)
	b, _ := json.Marshal(actual)
	if string(a) != string(b) {
		t.Fatalf("persisted fields changed: %s", encoded)
	}
}

func TestNormaAccumulatorKeepsParallelToolArguments(t *testing.T) {
	a := llm.NewAccumulator()
	for _, ev := range []llm.StreamEvent{
		{Type: llm.SEThinkingDelta, Text: "reason"}, {Type: llm.SEThinkingSignature, Text: "sig"},
		{Type: llm.SEToolUseStart, ToolIndex: 0, ToolID: "a", ToolName: "Read"},
		{Type: llm.SEToolUseStart, ToolIndex: 1, ToolID: "b", ToolName: "Read"},
		{Type: llm.SEToolInputJSON, ToolIndex: 1, Text: `{"path":"b"}`},
		{Type: llm.SEToolInputJSON, ToolIndex: 0, Text: `{"path":"a"}`},
		{Type: llm.SEMessageDelta, StopReason: "tool_use", Usage: llm.Usage{InputTokens: 7, OutputTokens: 3}},
	} {
		a.Add(ev)
	}
	m := a.Message()
	if len(m.Content) != 3 || m.Content[0].Signature != "sig" || string(m.Content[1].Input) != `{"path":"a"}` || string(m.Content[2].Input) != `{"path":"b"}` {
		t.Fatalf("parallel fields lost: %+v", m)
	}
	if a.StopReason != "tool_use" || a.Usage.InputTokens != 7 || a.Usage.OutputTokens != 3 {
		t.Fatalf("accounting lost: %+v", a.Usage)
	}
}

func TestHostUsesIndependentNormaDirectly(t *testing.T) {
	_, source, _, _ := runtime.Caller(0)
	root := filepath.Dir(filepath.Dir(source))
	obsolete := "github.com/Autumn-27/artex/" + "agent" + "sdk"
	original := "github.com/Autumn-27/" + "norma"
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case "third_party", "node_modules", ".git":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		for _, imp := range file.Imports {
			value, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				return err
			}
			if value == obsolete || strings.HasPrefix(value, obsolete+"/") || value == original || strings.HasPrefix(value, original+"/") {
				t.Errorf("obsolete import %s: %s", path, value)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "agent"+"sdk")); !os.IsNotExist(err) {
		t.Fatalf("obsolete SDK directory remains: %v", err)
	}
}
