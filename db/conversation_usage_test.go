package db

import (
	"fmt"
	"testing"
	"time"
)

// LatestConvUsage across run boundaries (the "context flashes 100%" bug):
// after a new user message lands but before the new run's first usage row,
// the newest sample is the previous run's cumulative counter. Reporting it
// raw makes the meter clamp to 100%; the gap case must instead pair it with
// its own run's previous distinct sample and flag Gap.
func TestLatestConvUsageInterRunGap(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		t.Skipf("postgres unavailable (%v) — skipping", err)
	}
	defer d.Close()

	suffix := time.Now().UnixNano()
	c, err := d.CreateConversation("mainagent", fmt.Sprintf("usage-gap-%d", suffix), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.DeleteConversation(c.ID) })
	appendAct := func(a Activity) {
		if _, err := d.AppendConvActivity(c.ID, a); err != nil {
			t.Fatal(err)
		}
	}

	// Run 1: user, two cumulative usage samples, terminal result duplicating the last.
	appendAct(Activity{Worker: "mainagent", Kind: "user", Summary: "q1"})
	appendAct(Activity{Worker: "mainagent", Kind: "usage", InputTokens: intPtr(10000), OutputTokens: intPtr(1000)})
	appendAct(Activity{Worker: "mainagent", Kind: "usage", InputTokens: intPtr(30000), OutputTokens: intPtr(3000)})
	appendAct(Activity{Worker: "mainagent", Kind: "result", InputTokens: intPtr(30000), OutputTokens: intPtr(3000)})

	u, has, err := d.LatestConvUsage(c.ID)
	if err != nil || !has {
		t.Fatalf("usage = %+v has=%v err=%v", u, has, err)
	}
	if u.Gap || !u.PrevSameRun || u.PrevInput != 10000 {
		t.Fatalf("in-run usage = %+v, want PrevSameRun with prev=10000, no gap", u)
	}

	// Run 2 starts (user row only): the gap must pair run-1's last sample with
	// its own predecessor, NOT report cum=30000 as a raw context size.
	appendAct(Activity{Worker: "mainagent", Kind: "user", Summary: "q2"})
	u, has, err = d.LatestConvUsage(c.ID)
	if err != nil || !has {
		t.Fatalf("gap usage = %+v has=%v err=%v", u, has, err)
	}
	if !u.Gap || !u.PrevSameRun || u.InputTokens != 30000 || u.PrevInput != 10000 {
		t.Fatalf("gap usage = %+v, want Gap with latest=30000 prev=10000", u)
	}

	// RenameConversationIfTitle: only the expected placeholder is replaced.
	if ok, err := d.RenameConversationIfTitle(c.ID, "别的标题", "不应写入"); err != nil || ok {
		t.Fatalf("conditional rename with wrong expected = %v %v, want false", ok, err)
	}
	if ok, err := d.RenameConversationIfTitle(c.ID, c.Title, "新标题"); err != nil || !ok {
		t.Fatalf("conditional rename = %v %v, want true", ok, err)
	}
	if ok, err := d.RenameConversationIfTitle(c.ID, c.Title, "再次写入"); err != nil || ok {
		t.Fatalf("second conditional rename = %v %v, want false (title moved)", ok, err)
	}
}

func intPtr(v int) *int { return &v }
