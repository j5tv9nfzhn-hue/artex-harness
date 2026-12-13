// Command harness-gate compares two replayed runs and exits non-zero when the
// candidate's behaviour is no longer consistent with the baseline.
// Exit codes: 0 consistent, 1 inconsistent, 2 invalid/empty/truncated input.
// File inputs accept a raw replay.Run or the conversation replay API envelope.
// Live inputs accept -base-conversation/-cand-conversation and historical
// -base-task/-cand-task. Each side must select exactly one source.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"strings"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/harness/consistency"
	"github.com/Autumn-27/artex/harness/replay"
)

func main() {
	var (
		baseFile = flag.String("base", "", "baseline replay JSON (raw run or {run,markdown,hash})")
		candFile = flag.String("cand", "", "candidate replay JSON (raw run or {run,markdown,hash})")
		baseTask = flag.Int64("base-task", 0, "baseline task id (read live from PostgreSQL)")
		candTask = flag.Int64("cand-task", 0, "candidate task id")
		baseConv = flag.Int64("base-conversation", 0, "baseline conversation id (read live from PostgreSQL)")
		candConv = flag.Int64("cand-conversation", 0, "candidate conversation id")
		dsn      = flag.String("dsn", os.Getenv("HARNESS_PG_DSN"), "PostgreSQL DSN for live inputs")
		from     = flag.Int64("from", 0, "first revision (0 = from the beginning)")
		to       = flag.Int64("to", 0, "last revision (0 = to the end)")
		tol      = flag.Float64("tol", 0.15, "tolerance for the soft distribution checks")
		jsonOut  = flag.Bool("json", false, "print the report as JSON")
	)
	flag.Parse()
	// An explicitly selected zero id is not an absent source. Reject it rather
	// than silently preferring a file on the same side.
	flag.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "base-task", "cand-task", "base-conversation", "cand-conversation":
			if f.Value.String() == "0" {
				fatal(f.Name + " 必须为正数")
			}
		}
	})
	if flag.NArg() != 0 {
		fatal("不接受位置参数")
	}
	if math.IsNaN(*tol) || math.IsInf(*tol, 0) || *tol < 0 || *tol > 1 {
		fatal("tol 必须在 [0,1] 范围内")
	}
	if (*baseFile != "" || *candFile != "") && (*from != 0 || *to != 0) {
		fatal("文件已包含范围，不能同时指定 -from/-to")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if *from < 0 || *to < 0 || (*to > 0 && *from > 0 && *to < *from) {
		fatal("范围参数冲突：必须满足 0<=from<=to（0 表示无界）")
	}
	if err := validateSide("baseline", *baseFile, *baseTask, *baseConv); err != nil {
		fatal(err.Error())
	}
	if err := validateSide("candidate", *candFile, *candTask, *candConv); err != nil {
		fatal(err.Error())
	}
	if noSide(*baseFile, *baseTask, *baseConv) || noSide(*candFile, *candTask, *candConv) {
		fatal("必须同时提供 baseline 和 candidate，且每侧只能提供一种输入")
	}

	if err := assertTerminal(ctx, *dsn, *baseTask); err != nil {
		fatal("baseline: " + err.Error())
	}
	if err := assertTerminal(ctx, *dsn, *candTask); err != nil {
		fatal("candidate: " + err.Error())
	}
	base, baseLabel, err := load(ctx, *baseFile, *baseTask, *baseConv, *dsn, *from, *to)
	if err != nil {
		fatal("baseline: " + err.Error())
	}
	cand, candLabel, err := load(ctx, *candFile, *candTask, *candConv, *dsn, *from, *to)
	if err != nil {
		fatal("candidate: " + err.Error())
	}
	if err := validateRun(base); err != nil {
		fatal("baseline: " + err.Error())
	}
	if err := validateRun(cand); err != nil {
		fatal("candidate: " + err.Error())
	}

	t := consistency.DefaultTolerance()
	t.ToolDistribution, t.TerminalReasons = *tol, *tol
	rep := consistency.Compare(baseLabel, candLabel, base, cand, t)
	if *jsonOut {
		b, _ := json.MarshalIndent(rep, "", "  ")
		fmt.Println(string(b))
	} else {
		printReport(rep)
	}
	if !rep.Passed {
		os.Exit(1)
	}
}

func noSide(file string, task, conv int64) bool { return file == "" && task <= 0 && conv <= 0 }

func validateSide(name, file string, task, conv int64) error {
	n := 0
	if file != "" {
		n++
	}
	if task > 0 {
		n++
	}
	if conv > 0 {
		n++
	}
	if n > 1 {
		return fmt.Errorf("%s 输入冲突：文件、task、conversation 只能选一个", name)
	}
	if task < 0 || conv < 0 {
		return fmt.Errorf("%s id 必须为正数", name)
	}
	return nil
}

func load(ctx context.Context, file string, taskID, convID int64, dsn string, from, to int64) (*replay.Run, string, error) {
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	if err := validateSide("input", file, taskID, convID); err != nil {
		return nil, "", err
	}
	if file != "" {
		run, err := loadFile(file)
		if err != nil {
			return nil, "", err
		}
		return run, file, nil
	}
	if taskID > 0 {
		if strings.TrimSpace(dsn) == "" {
			return nil, "", errors.New("需要 DSN（-dsn 或 HARNESS_PG_DSN）才能按 task 读取回放")
		}
		d, err := db.OpenReadOnly(ctx, dsn)
		if err != nil {
			return nil, "", err
		}
		defer d.Close()
		run, err := replay.Load(ctx, d, taskID, from, to)
		if err != nil {
			return nil, "", err
		}
		if run.ItemCount() == 0 && len(run.Turns) == 0 {
			return nil, "", errors.New("task 回放为空")
		}
		return run, fmt.Sprintf("task#%d", taskID), nil
	}
	if convID > 0 {
		if strings.TrimSpace(dsn) == "" {
			return nil, "", errors.New("需要 DSN（-dsn 或 HARNESS_PG_DSN）才能按 conversation 读取回放")
		}
		d, err := db.OpenReadOnly(ctx, dsn)
		if err != nil {
			return nil, "", err
		}
		defer d.Close()
		run, err := replay.LoadConversation(ctx, d, convID, from, to)
		if err != nil {
			return nil, "", err
		}
		if run.ItemCount() == 0 && len(run.Turns) == 0 {
			return nil, "", errors.New("conversation 回放为空")
		}
		return run, fmt.Sprintf("conversation#%d", convID), nil
	}
	return nil, "", errors.New("缺少输入")
}

type replayEnvelope struct {
	Run      *replay.Run `json:"run"`
	Markdown string      `json:"markdown"`
	Hash     string      `json:"hash"`
}

func loadFile(path string) (*replay.Run, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(strings.TrimSpace(string(b))) == 0 {
		return nil, errors.New("回放文件为空")
	}
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.DisallowUnknownFields()
	var raw map[string]json.RawMessage
	if err := dec.Decode(&raw); err != nil {
		return nil, fmt.Errorf("decode %s: %w", path, err)
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return nil, errors.New("回放必须恰好包含一个 JSON 对象")
	}
	if len(raw) == 0 {
		return nil, errors.New("回放输入为空")
	}
	if _, ok := raw["run"]; ok {
		allowed := map[string]bool{"run": true, "markdown": true, "hash": true}
		for k := range raw {
			if !allowed[k] {
				return nil, fmt.Errorf("回放 envelope 未知字段 %q", k)
			}
		}
		var env replayEnvelope
		b2, _ := json.Marshal(raw)
		dec = json.NewDecoder(strings.NewReader(string(b2)))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&env); err != nil {
			return nil, fmt.Errorf("decode envelope: %w", err)
		}
		if env.Run == nil {
			return nil, errors.New("回放 envelope 缺少 run")
		}
		if err := validateRun(env.Run); err != nil {
			return nil, err
		}
		if _, present := raw["markdown"]; present && env.Markdown != replay.RenderMarkdown(env.Run) {
			return nil, errors.New("回放 envelope markdown 与 run 不一致")
		}
		if _, present := raw["hash"]; present && env.Hash != env.Run.Hash() {
			return nil, errors.New("回放 envelope hash 与 run 不一致")
		}
		return env.Run, nil
	}
	var run replay.Run
	b2, _ := json.Marshal(raw)
	dec = json.NewDecoder(strings.NewReader(string(b2)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&run); err != nil {
		return nil, fmt.Errorf("decode run: %w", err)
	}
	if err := validateRun(&run); err != nil {
		return nil, err
	}
	return &run, nil
}

func validateRun(run *replay.Run) error {
	if run == nil || run.ItemCount() == 0 {
		return errors.New("回放输入为空")
	}
	if run.Truncated {
		return errors.New("回放已截断，不能用于判定")
	}
	if strings.TrimSpace(run.Task) == "" || run.ExplorationID < 0 || run.From < 0 || run.To < 0 || (run.To > 0 && run.From > run.To) {
		return errors.New("回放身份或范围无效")
	}
	seen := make(map[int64]bool)
	previous := int64(-1)
	for _, turn := range run.Turns {
		if turn.Revision <= previous || turn.Revision < run.From || (run.To > 0 && turn.Revision > run.To) {
			return errors.New("回放轮次重复、乱序或超出范围")
		}
		previous = turn.Revision
		if len(turn.Items) == 0 && strings.TrimSpace(turn.Kind) == "" {
			return errors.New("回放包含空轮次")
		}
		var prevID int64
		for _, item := range turn.Items {
			if item.Revision != turn.Revision || item.ActivityID <= prevID || seen[item.ActivityID] || strings.TrimSpace(item.Kind) == "" {
				return errors.New("回放活动身份、顺序或 kind 无效")
			}
			prevID, seen[item.ActivityID] = item.ActivityID, true
		}
	}
	return nil
}

func printReport(rep consistency.Report) {
	verdict := "一致"
	if !rep.Passed {
		verdict = "不一致"
	}
	fmt.Printf("harness-gate · %s\n", verdict)
	fmt.Printf("  base = %s  (fingerprint %s)\n", rep.Base, short(rep.BaseFP))
	fmt.Printf("  cand = %s  (fingerprint %s)\n", rep.Cand, short(rep.CandFP))
	fmt.Printf("  blocked events in candidate = %d\n\n", rep.Blocked)
	for _, c := range rep.Checks {
		mark := "PASS"
		if !c.Passed {
			mark = "FAIL"
		}
		hard := "soft"
		if c.Hard {
			hard = "HARD"
		}
		fmt.Printf("  [%-4s][%-4s] %-20s %s\n", mark, hard, c.Name, c.Detail)
	}
	fmt.Println()
	if rep.Passed {
		fmt.Println("结论：候选行为与基线一致。")
	} else {
		fmt.Println("结论：候选行为与基线不一致。")
	}
}

func short(h string) string {
	if len(h) > 12 {
		return h[:12]
	}
	return h
}

func fatal(message string) { fmt.Fprintln(os.Stderr, message); os.Exit(2) }

func assertTerminal(ctx context.Context, dsn string, taskID int64) error {
	if taskID <= 0 || strings.TrimSpace(dsn) == "" {
		return nil
	}
	d, err := db.OpenReadOnly(ctx, dsn)
	if err != nil {
		return err
	}
	defer d.Close()
	t, err := d.GetTask(taskID)
	if err != nil {
		return err
	}
	if t == nil {
		return fmt.Errorf("task %d not found", taskID)
	}
	if t.Status != "done" && t.Status != "failed" && t.Status != "timeout" {
		return fmt.Errorf("task %d 状态=%s（未终态）：请等它结束再比对", taskID, t.Status)
	}
	return nil
}
