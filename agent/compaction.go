package agent

import "github.com/Autumn-27/artex/db"

// loadColdGraph reads the exploration's nodes + edges and builds the cold-graph
// view plus an id→node index.
//
// 历史注记（ADR-0006 去双轨）：原 Compactor（每轮 planner 触发的冷节点压缩维护）
// 随旧 planner/worker 管线一并移除——它只在 planner 回合后跑，HARNESS 单 agent
// 不产生那种回合节律。保留 loadColdGraph 是因为 graph_overview 的渲染端
// (tools.go/tools_digest.go) 仍需要 hotSet 做 digest 覆盖的复活判定。
func loadColdGraph(ts *db.ExplorationStore) (*coldGraph, map[int64]*db.Node, error) {
	// Must see the WHOLE graph, not the default row caps — pass a very
	// high limit so the LIMIT clause is effectively unbounded for real task sizes.
	const allRows = 1 << 30
	nodes, err := ts.Nodes(allRows)
	if err != nil {
		return nil, nil, err
	}
	edges, err := ts.Edges(allRows)
	if err != nil {
		return nil, nil, err
	}
	cgNodes := make([]cgNode, 0, len(nodes))
	byID := make(map[int64]*db.Node, len(nodes))
	for _, n := range nodes {
		cgNodes = append(cgNodes, cgNode{ID: n.ID, Kind: n.Kind, State: n.State})
		byID[n.ID] = n
	}
	cgEdges := make([]cgEdge, 0, len(edges))
	for _, e := range edges {
		cgEdges = append(cgEdges, cgEdge{From: e.From, Rel: e.Rel, To: e.To})
	}
	return newColdGraph(cgNodes, cgEdges), byID, nil
}
