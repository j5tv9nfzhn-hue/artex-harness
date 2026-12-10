package server

// 上报发现的自动流量关联（ADR-0009 的补充）：验证轴只认结构化信号，而模型在
// 对话里真实复核漏洞时，留下的往往只是「证据文本里贴了请求」——它不一定顺手
// 调 bind_finding_traffic，面板就显示「待验证」，与事实脱节。这里在登记后按
// 证据文本里的请求形态匹配本对话已录制的流量并自动绑定（role=supporting，
// 注明可调整）。匹配刻意保守：method+path 必须同时命中，host 出现时必须一致；
// 每条模式最多取最近 2 条，总量上限 4 条；未开捕获/无命中时静默跳过。

import (
	"context"
	"log"
	"regexp"
	"strings"

	"github.com/Autumn-27/artex/db"
)

type evidenceRef struct {
	Method string
	Host   string // 空 = 证据只给了路径
	Path   string
}

var (
	evidenceURLRe = regexp.MustCompile(`(?i)https?://([^\s"'<>()\[\],/]+)([/?#][^\s"'<>()\[\],]*)?`)
	evidenceReqRe = regexp.MustCompile(`(?i)\b(GET|POST|PUT|PATCH|DELETE|HEAD)\s+(/[^\s"'<>()\[\],]+)`)
)

// evidenceRefs extracts request shapes from free-text evidence, in order, deduped,
// capped at 6. Query/fragment is stripped (matching is on path).
func evidenceRefs(text string) []evidenceRef {
	var out []evidenceRef
	seen := map[string]bool{}
	add := func(r evidenceRef) {
		key := r.Method + " " + r.Host + " " + r.Path
		if r.Path == "" || seen[key] {
			return
		}
		seen[key] = true
		out = append(out, r)
	}
	for _, m := range evidenceReqRe.FindAllStringSubmatch(text, -1) {
		p := m[2]
		if i := strings.IndexAny(p, "?#"); i >= 0 {
			p = p[:i]
		}
		add(evidenceRef{Method: strings.ToUpper(m[1]), Path: p})
	}
	for _, m := range evidenceURLRe.FindAllStringSubmatch(text, -1) {
		host := m[1]
		if i := strings.IndexByte(host, '/'); i >= 0 {
			host = host[:i]
		}
		p := "/"
		if m[2] != "" {
			p = m[2]
			if i := strings.IndexAny(p, "?#"); i >= 0 {
				p = p[:i]
			}
		}
		// URL 本身没写方法时 GET 是常见访问形态；同时给出一份 GET 与裸路径，
		// 裸路径允许复用上面已提取的方法。
		add(evidenceRef{Method: "GET", Host: host, Path: p})
	}
	if len(out) > 6 {
		out = out[:6]
	}
	return out
}

// autoBindFindingTraffic matches recorded exchanges for this conversation against
// the finding's evidence text and binds the hits. Errors only log: a lost
// auto-binding must never fail the report call.
func (s *Server) autoBindFindingTraffic(ctx context.Context, convID, findingID int64, text string) {
	if s.m == nil {
		return
	}
	tr := s.m.traffic.Load()
	if tr == nil || !s.m.TrafficEnabled() || convID <= 0 || findingID <= 0 {
		return
	}
	refs := evidenceRefs(text)
	if len(refs) == 0 {
		return
	}
	conv, err := s.m.pg.GetConversation(convID)
	if err != nil || conv == nil {
		return
	}
	dbh := tr.DB()
	var ids []string
	seen := map[string]bool{}
	for _, r := range refs {
		q := `SELECT id FROM exchanges WHERE ts >= ? AND method = ? AND path = ?`
		args := []any{conv.CreatedAt.Unix(), r.Method, r.Path}
		if r.Host != "" {
			q += ` AND host = ?`
			args = append(args, r.Host)
		}
		q += ` ORDER BY ts DESC LIMIT 2`
		rows, err := dbh.Query(q, args...)
		if err != nil {
			log.Printf("[finding] 自动匹配流量失败(conv=%d): %v", convID, err)
			return
		}
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err == nil && !seen[id] {
				seen[id] = true
				ids = append(ids, id)
			}
		}
		rows.Close()
		if len(ids) >= 4 {
			break
		}
	}
	if len(ids) == 0 {
		return
	}
	if len(ids) > 4 {
		ids = ids[:4]
	}
	out := make([]db.TrafficRef, 0, len(ids))
	for _, id := range ids {
		out = append(out, db.TrafficRef{TrafficID: id, Role: "supporting", Note: "上报时按证据文本自动匹配，可调整"})
	}
	if _, err := s.evidenceStore().Bind(ctx, findingID, out); err != nil {
		log.Printf("[finding] 自动绑定流量失败(finding=%d): %v", findingID, err)
		return
	}
	log.Printf("[finding] finding=%d 自动关联 %d 条已录制流量", findingID, len(ids))
}
