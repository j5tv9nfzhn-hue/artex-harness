package server

import "log"

// skillRuntimeCaps supplies the per-turn facts the skill-routing prompt needs:
// whether traffic capture is on (evidence binding usable) and whether the
// browser MCP has cached tools (execution proofs usable). Both read live so a
// toggle takes effect on the next turn; DB errors degrade to "unavailable"
// (the routing text then tells the model to fall back, which is always safe).
func (s *Server) skillRuntimeCaps() (traffic, browser bool) {
	if s.m == nil {
		return false, false
	}
	traffic = s.m.TrafficEnabled()
	if s.m.pg != nil {
		var cached int
		err := s.m.pg.QueryRow(`SELECT count(*) FROM mcp_tools_cache c JOIN mcp_servers s ON s.id = c.server_id WHERE s.name = 'browser' AND s.enabled`).Scan(&cached)
		if err != nil {
			log.Printf("[skills] 统计 browser 工具缓存失败: %v", err)
		}
		browser = cached > 0
	}
	return traffic, browser
}
