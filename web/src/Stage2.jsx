// 流量面板：录制代理抓到的交换列表与单条详情。
// 挂在 System 侧栏的「流量」标签里，复用该面板的 tab + 卡片样式。
//
// Backend contract (server/traffic.go):
//   GET /api/traffic?host=&method=&status=&q=&page=&size=
//       {enabled, proxy, count, total, exchanges[{id,ts,host,method,url,status,content_type,resp_len}]}
//   GET /api/traffic/exchange?id=         {req, resp}
import { useCallback, useEffect, useRef, useState } from "react";
import ThemeSelect from "./ThemeSelect.jsx";
import { Badge, Box, Button, Code, Flex, IconButton, ScrollArea, Text, TextField as RTextField } from "./ui.jsx";
import { CheckCircle2, Copy, Download, Play, RefreshCw, XCircle } from "lucide-react";
import Markdown from "react-markdown";
import remarkGfm from "remark-gfm";
import { authHeaders, authedFetch, errorText } from "./lib/auth.js";

async function apiJSON(path, opts) {
  const r = await authedFetch(path, { credentials: "include", ...opts });
  if (!r.ok) {
    const err = new Error(await errorText(r));
    err.status = r.status;
    throw err;
  }
  return r.json();
}

// patchFindingConfirm tries to mark a finding confirmed. On 422 it
// returns {ok:false, reasons[]} instead of throwing, so the caller can
// show the gate failures and offer a human override.
export async function patchFindingConfirm(findingId, humanOverride) {
  const body = { status: "confirmed" };
  if (humanOverride) body.human_override = humanOverride;
  const r = await authedFetch(`/api/exploration/findings/${findingId}`, {
    method: "PATCH", credentials: "include",
    headers: { ...authHeaders(), "Content-Type": "application/json" },
    body: JSON.stringify(body),
  });
  if (r.ok) return { ok: true };
  let reasons = [];
  let message = "";
  try {
    const j = await r.json();
    if (Array.isArray(j.reasons)) reasons = j.reasons;
    message = j.error || "";
  } catch {
    message = await errorText(r);
  }
  if (r.status === 422 && reasons.length) return { ok: false, reasons, message };
  return { ok: false, reasons, message: message || `HTTP ${r.status}` };
}

const KIND_LABEL = {
  finding_reported: "漏洞登记",
  evidence_bound: "证据绑定",
  retest_verdict: "复测结论",
  finding_confirmed: "确认",
  finding_rejected: "驳回 / 误报",
  human_override: "人工越过",
  report_generated: "生成报告",
  traffic_replay: "流量重放",
};

function shortHash(h) {
  return typeof h === "string" && h.length > 12 ? h.slice(0, 12) : (h || "—");
}

function fmtTime(ts) {
  if (!ts) return "—";
  const d = new Date(ts);
  return Number.isNaN(d.getTime()) ? String(ts) : d.toLocaleString();
}

function statusTone(status) {
  if (status >= 200 && status < 300) return "green";
  if (status >= 300 && status < 400) return "blue";
  if (status >= 400 && status < 500) return "amber";
  if (status >= 500) return "red";
  return "gray";
}

function statusClass(status) {
  if (status >= 200 && status < 300) return "2xx";
  if (status >= 300 && status < 400) return "3xx";
  if (status >= 400 && status < 500) return "4xx";
  if (status >= 500 && status < 600) return "5xx";
  return "other";
}

// --- F12 traffic table + replay ----------------------------------------
export function TrafficPanel({ onPick }) {
  const [host, setHost] = useState("");
  const [method, setMethod] = useState("");
  const [status, setStatus] = useState("");
  const [q, setQ] = useState("");
  const [page, setPage] = useState(0);
  const [data, setData] = useState(null);
  const [err, setErr] = useState("");
  const [busy, setBusy] = useState(false);
  const [selected, setSelected] = useState(null);
  const [detail, setDetail] = useState(null);
  const [detailErr, setDetailErr] = useState("");
  const detailEpoch = useRef(0);
  const listEpoch = useRef(0);
  useEffect(() => () => { detailEpoch.current++; listEpoch.current++; }, []);

  const load = useCallback(async (p) => {
    const mine = ++listEpoch.current;
    setBusy(true); setErr("");
    try {
      const qs = new URLSearchParams({ page: String(p), size: "50" });
      if (host.trim()) qs.set("host", host.trim());
      if (method) qs.set("method", method);
      if (status) qs.set("status", status);
      if (q.trim()) qs.set("q", q.trim());
      const result = await apiJSON(`/api/traffic?${qs.toString()}`);
      if (mine !== listEpoch.current) return;
      setData(result); setPage(p);
    } catch (e) { if (mine === listEpoch.current) setErr(e.message); }
    finally { if (mine === listEpoch.current) setBusy(false); }
  }, [host, method, status, q]);

  useEffect(() => { detailEpoch.current++; setSelected(null); setDetail(null); setDetailErr(""); load(0); }, [load]);

  const openExchange = async (row) => {
    const mine = ++detailEpoch.current;
    setSelected(row); setDetail(null); setDetailErr("");
    try {
      const result = await apiJSON(`/api/traffic/exchange?id=${encodeURIComponent(row.id)}`);
      if (mine === detailEpoch.current) setDetail(result);
    } catch (e) { if (mine === detailEpoch.current) setDetailErr(e.message); }
  };

  return (
    <ScrollArea style={{ flex: 1, minHeight: 0 }}>
      <Box px="3" py="2">
        <Flex gap="2" mb="2" wrap="wrap" align="center">
          <RTextField.Root size="1" placeholder="host 过滤" value={host} onChange={(e) => setHost(e.target.value)} style={{ width: 130 }} />
          <ThemeSelect value={method} onValueChange={setMethod} className="traffic-select" aria-label="方法过滤"
            options={[{ value: "", label: "全部方法" }, ...["GET", "POST", "PUT", "PATCH", "DELETE"].map(value => ({ value, label: value }))]} />
          <ThemeSelect value={status} onValueChange={setStatus} className="traffic-select" aria-label="状态过滤"
            options={[{ value: "", label: "全部状态" }, ...["2xx", "3xx", "4xx", "5xx"].map(value => ({ value, label: value }))]} />
          <RTextField.Root size="1" placeholder="搜索 URL / 内容" value={q} onChange={(e) => setQ(e.target.value)} style={{ width: 130 }} />
          <Button size="1" variant="soft" onClick={() => load(0)} disabled={busy}>筛选</Button>
          <Box style={{ marginLeft: "auto" }} />
          <Text size="1" color="gray">{data ? `共 ${data.total} 条` : "读取中…"}</Text>
        </Flex>
        {data && data.enabled === false ? (
          <Text size="1" color="amber" style={{ display: "block", marginBottom: 8, lineHeight: 1.6 }}>
            流量记录未启用：这里只显示已抓到的历史流量。开启后代理地址 {data.proxy || "—"}。
          </Text>
        ) : null}
        {err ? <Text size="1" color="red">{err} <Button size="1" variant="soft" onClick={() => load(page)}>重试</Button></Text> : null}

        {(data?.exchanges || []).map((row) => (
          <div key={row.id} className={"cap-row traffic-row" + (selected?.id === row.id ? " selected" : "")}
               onClick={() => openExchange(row)} role="button" tabIndex={0}
               onKeyDown={(e) => { if (e.key === "Enter") openExchange(row); }}>
            <Flex align="center" gap="2" style={{ width: "100%" }}>
              <Text size="1" weight="medium" className="mono" style={{ minWidth: 44 }}>{row.method}</Text>
              <Badge size="1" variant="soft" color={statusTone(row.status)}>{row.status}</Badge>
              <Text size="1" className="mono" truncate>{row.url}</Text>
              <Box style={{ marginLeft: "auto" }} />
              <Text size="1" color="gray" style={{ whiteSpace: "nowrap" }}>{fmtBytes(row.resp_len)}</Text>
            </Flex>
            <div className="cap-detail mono">{row.host} · {fmtTime(row.ts)}{row.content_type ? ` · ${row.content_type}` : ""}</div>
          </div>
        ))}
        {data && !(data.exchanges || []).length ? (
          <Text size="1" color="gray">没有匹配的流量。改宽过滤条件，或确认流量记录已开启并有请求经过代理。</Text>
        ) : null}
        {!data && !err ? <Text size="1" color="gray">读取中…</Text> : null}

        {data ? (
          <Flex gap="2" mt="2" align="center">
            <Button size="1" variant="soft" disabled={page <= 0 || busy} onClick={() => load(page - 1)}>上一页</Button>
            <Text size="1" color="gray">第 {page + 1} 页</Text>
            <Button size="1" variant="soft" disabled={busy || (data.exchanges || []).length < 50} onClick={() => load(page + 1)}>下一页</Button>
          </Flex>
        ) : null}

        {selected ? (
          <>
            <Flex align="center" gap="2" mt="3" mb="2">
              <Text size="1" weight="medium">选中请求</Text>
              <Badge size="1" variant="soft" color={statusTone(selected.status)}>{selected.status} · {statusClass(selected.status)}</Badge>
              <Box style={{ marginLeft: "auto" }} />
              {onPick ? <Button size="1" variant="soft" disabled={!detail || !!detailErr} onClick={() => onPick(selected)}>选择此流量</Button> : null}
            </Flex>
            {detailErr ? <Text size="1" color="red" role="alert">预览失败：{detailErr} <Button size="1" variant="soft" onClick={() => openExchange(selected)}>重试预览</Button></Text> : !detail ? <Text size="1" color="gray">正在读取预览…</Text> : null}
            {detail ? (
              <>
                <Text size="1" weight="medium" style={{ display: "block", margin: "6px 0 4px" }}>请求</Text>
                <pre className="replay-md">{detail.req || "(空)"}</pre>
                <Text size="1" weight="medium" style={{ display: "block", margin: "6px 0 4px" }}>响应</Text>
                <pre className="replay-md">{detail.resp || "(空)"}</pre>
              </>
            ) : null}
          </>
        ) : null}
      </Box>
    </ScrollArea>
  );
}

function fmtBytes(n) {
  if (!n && n !== 0) return "—";
  if (n < 1024) return `${n} B`;
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`;
  return `${(n / 1024 / 1024).toFixed(1)} MB`;
}

export function GateFailure({ reasons, onOverride, overrideBusy }) {
  const [reason, setReason] = useState("");
  if (!reasons?.length) return null;
  return (
    <Box mt="1">
      <Text size="1" color="red" style={{ display: "block", lineHeight: 1.6 }}>
        验证门未通过，无法标记为已确认：
      </Text>
      {reasons.map((r, i) => (
        <Text key={i} size="1" color="red" style={{ display: "block", lineHeight: 1.6 }}>· {r}</Text>
      ))}
      <Flex gap="2" mt="2" align="center">
        <RTextField.Root size="1" placeholder="人工越过理由（必填，会写入审计链）" value={reason}
                    onChange={(e) => setReason(e.target.value)} style={{ flex: 1 }} />
        <Button size="1" variant="soft" disabled={!reason.trim() || overrideBusy}
                onClick={() => onOverride(reason.trim())}>
          人工越过确认
        </Button>
      </Flex>
    </Box>
  );
}
