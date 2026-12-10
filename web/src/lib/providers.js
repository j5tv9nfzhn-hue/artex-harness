export const formatLabel = format => ({ openai: "OpenAI 兼容", anthropic: "Anthropic", "openai-responses": "OpenAI Responses" }[format] || format || "未指定协议");

export function providerLabel(profile) {
  const custom = profile?.provider_name?.trim();
  if (custom) return custom;
  try { if (profile?.base_url) return new URL(profile.base_url).host; } catch { /* Protocol fallback for legacy addresses. */ }
  return formatLabel(profile?.format);
}

/** Providers own their label now; profiles only carry a copy for model pickers. */
export function providerDisplayName(provider) {
  const custom = provider?.name?.trim();
  if (custom) return custom;
  try { if (provider?.base_url) return new URL(provider.base_url).host; } catch { /* Protocol fallback for legacy addresses. */ }
  return formatLabel(provider?.format);
}

export function modelLabel(profile) {
  if (!profile) return "未配置模型";
  return `${providerLabel(profile)} · ${profile.name || profile.model}`;
}

/** Settings uses the provider list (empty providers included); never regroup by
 *  connection tuple client-side — that grouping was a display-only stand-in for
 *  the persisted container and made a deleted last model look like a deleted
 *  provider. */
export function providerList(data) {
  const list = Array.isArray(data) ? data : data?.providers;
  if (!Array.isArray(list)) throw new Error("供应商列表格式无效，请重试");
  return list;
}
