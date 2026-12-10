package server

import (
	"testing"

	"github.com/Autumn-27/artex/db"
)

// ADR-0009: DTO 的 verified/verify_source 由证据信号折算（规则单源在
// harness/verify.EvidenceStatus），登记本身不产生已验证。
func TestFindingFromDBVerificationFields(t *testing.T) {
	cases := []struct {
		name       string
		f          *db.DBFinding
		wantOK     bool
		wantSource string
	}{
		{"traffic bound", &db.DBFinding{ID: 1, TrafficCount: 1}, true, "traffic"},
		{"retest reproduced", &db.DBFinding{ID: 2, RetestReproduced: true}, true, "retest"},
		{"both signals", &db.DBFinding{ID: 3, TrafficCount: 2, RetestReproduced: true}, true, "traffic+retest"},
		{"text claim only", &db.DBFinding{ID: 4, Evidence: "命令输出……"}, false, ""},
		{"bare candidate", &db.DBFinding{ID: 5}, false, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := findingFromDB(tc.f, nil)
			if d.Verified != tc.wantOK || d.VerifySource != tc.wantSource {
				t.Fatalf("verified=%v source=%q, want (%v, %q)", d.Verified, d.VerifySource, tc.wantOK, tc.wantSource)
			}
		})
	}
}
