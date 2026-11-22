export const formatLabel = format => ({ openai: "OpenAI 兼容", anthropic: "Anthropic", "openai-responses": "OpenAI Responses" }[format] || format || "未指定协议");

export function providerLabel(profile) {
  const custom = profile?.provider_name?.trim();
  if (custom) return custom;
  try { if (profile?.base_url) return new URL(profile.base_url).host; } catch { /* Protocol fallback for legacy addresses. */ }
  return formatLabel(profile?.format);
}

export function modelLabel(profile) {
  if (!profile) return "未配置模型";
  return `${providerLabel(profile)} · ${profile.name || profile.model}`;
}

/** A display name is distinct from the protocol and each model's own name. */
export function groupProviders(profiles) {
  const groups = new Map();
  for (const profile of profiles) {
    const provider_name = profile.provider_name?.trim() || "";
    const key = JSON.stringify([provider_name, profile.format || "openai", profile.base_url || "", profile.proxy || ""]);
    if (!groups.has(key)) groups.set(key, { key, id: profile.id, provider_name, format: profile.format,
      base_url: profile.base_url, proxy: profile.proxy, api_key_hint: profile.api_key_hint, models: [] });
    const group = groups.get(key);
    if (profile.api_key_hint) group.api_key_hint = profile.api_key_hint;
    group.models.push(profile);
  }
  return [...groups.values()];
}
