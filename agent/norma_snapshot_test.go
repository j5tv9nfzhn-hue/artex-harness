package agent

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
)

// A local replace hides stale require versions and does not prove that the
// embedded core is the release we claim. Check the identity and bytes together.
func TestIndependentNormaSnapshot(t *testing.T) {
	_, source, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot resolve source location")
	}
	root := filepath.Clean(filepath.Join(filepath.Dir(source), ".."))
	const module = "github.com/j5tv9nfzhn-hue/norma"
	var lock struct {
		Repository     string `json:"repository"`
		Module         string `json:"module"`
		Version        string `json:"version"`
		Commit         string `json:"commit"`
		SnapshotSHA256 string `json:"snapshot_sha256"`
	}
	read := func(name string) []byte {
		t.Helper()
		body, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		return body
	}
	if err := json.Unmarshal(read("third_party/norma.lock.json"), &lock); err != nil {
		t.Fatal(err)
	}
	if lock.Module != module || lock.Repository != "https://"+module || !strings.HasPrefix(lock.Version, "v") {
		t.Fatalf("unexpected independent core identity: %+v", lock)
	}
	if decoded, err := hex.DecodeString(lock.Commit); err != nil || len(decoded) != 20 {
		t.Fatalf("invalid pinned Git commit: %q", lock.Commit)
	}
	require, replace := false, false
	for _, line := range strings.Split(string(read("go.mod")), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 && fields[0] == module && fields[1] == lock.Version {
			require = true
		}
		if len(fields) == 4 && fields[0] == "replace" && fields[1] == module && fields[2] == "=>" && fields[3] == "./third_party/norma" {
			replace = true
		}
	}
	if !require || !replace {
		t.Fatal("root require/replace must match the independent core lock")
	}
	if !strings.HasPrefix(string(read("third_party/norma/go.mod")), "module "+module+"\n") {
		t.Fatal("embedded module identity differs from the independent core")
	}

	vendor := filepath.Join(root, "third_party", "norma")
	var records []string
	err := filepath.WalkDir(vendor, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.Name() == ".git" || entry.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("snapshot must not contain Git metadata or symlinks: %s", path)
		}
		if entry.IsDir() {
			return nil
		}
		body, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(vendor, path)
		if err != nil {
			return err
		}
		records = append(records, fmt.Sprintf("%x  %s\n", sha256.Sum256(body), filepath.ToSlash(relative)))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// Sort by relative path, not by content hash; the update tool uses the same
	// manifest format so Git and the embedded directory can be compared exactly.
	sort.Slice(records, func(i, j int) bool { return records[i][66:] < records[j][66:] })
	actual := fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(records, ""))))
	if actual != lock.SnapshotSHA256 {
		t.Fatalf("Norma snapshot changed without updating the pinned release: got %s, lock %s", actual, lock.SnapshotSHA256)
	}
}
