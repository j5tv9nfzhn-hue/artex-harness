import { requestJSON } from "./request.js";

export const TRAFFIC_ROLES = [
  { value: "baseline", label: "基线 · 正常请求/对照" },
  { value: "proof", label: "证明 · 展示漏洞复现" },
  { value: "verification", label: "验证 · 修复或复测核验" },
  { value: "supporting", label: "辅助 · 补充上下文" },
];

export function bindFindingTraffic(findingId, refs, options) {
  if (!refs.length) throw new Error("请先选择真实流量");
  const traffic_refs = refs.map(({ traffic_id, role, note }) => {
    if (!traffic_id || !TRAFFIC_ROLES.some(item => item.value === role)) throw new Error("流量 ID 或用途无效");
    return { traffic_id: String(traffic_id), role, note: note || "" };
  });
  return requestJSON(`/api/exploration/findings/${encodeURIComponent(findingId)}/traffic`, {
    method: "POST", body: JSON.stringify({ traffic_refs }),
  }, options);
}
