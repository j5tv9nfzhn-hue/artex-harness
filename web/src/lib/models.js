const profileNumber = value => {
  const id = Number(value);
  return Number.isSafeInteger(id) && id > 0 ? id : null;
};

export function profileList(data) {
  const list = Array.isArray(data) ? data : data?.profiles ?? data?.items;
  if (!Array.isArray(list)) throw new Error("模型列表格式无效，请重试");
  return list;
}

export function defaultProfileId(profiles) {
  const profile = profiles.find(p => p.is_default && profileNumber(p.id));
  return profile ? String(profileNumber(profile.id)) : "";
}

/** A conversation owns its model choice; a stale pin falls back to the default. */
export function conversationProfileId(conversation, profiles) {
  const pinned = profileNumber(conversation?.llm_profile_id);
  if (pinned && profiles.some(p => profileNumber(p.id) === pinned)) return String(pinned);
  return defaultProfileId(profiles);
}

/** An explicit task chain must never silently display the global default. */
export function taskProfileId(task, profiles) {
  const available = new Set(profiles.map(p => profileNumber(p.id)).filter(Boolean));
  const active = profileNumber(task?.active_llm_profile_id);
  if (active && available.has(active)) return String(active);
  if (task?.llm_failover_state === "chain_exhausted") return "";
  const chain = Array.isArray(task?.llm_profile_ids) ? task.llm_profile_ids : [];
  if (chain.length) {
    const first = chain.map(profileNumber).find(id => available.has(id));
    return first ? String(first) : "";
  }
  // A missing active profile is still an explicit task choice.
  return active ? "" : defaultProfileId(profiles);
}

/** Preserve the task's valid fallback order while explicitly selecting a model. */
export function taskModelChange(task, profiles, selected) {
  const available = new Set(profiles.map(p => profileNumber(p.id)).filter(Boolean));
  const id = profileNumber(selected);
  if (!id || !available.has(id)) throw new Error("所选模型已不可用，请刷新模型列表");
  const chain = [...new Set((Array.isArray(task?.llm_profile_ids) ? task.llm_profile_ids : [])
    .map(profileNumber).filter(value => value && available.has(value)))];
  if (!chain.includes(id)) chain.push(id);
  return { llm_profile_ids: chain, active_llm_profile_id: id };
}

export function firstNewDefaultId(profiles, createdIds) {
  if (defaultProfileId(profiles)) return null;
  return createdIds.map(profileNumber).find(Boolean) || null;
}

/**
 * Reasoning-effort options for a profile, from the model's known catalog.
 * The backend DTO carries `reasoning_efforts` (catalog-derived); for models
 * without a catalog entry we only offer the profile's single configured
 * effort (if any) — never invent a low/medium/high ladder the endpoint may
 * reject. Unknown + unconfigured ⇒ [] (inherit-only in the UI).
 */
export function reasoningOptionsForProfile(profile) {
  if (!profile) return [];
  if (Array.isArray(profile.reasoning_efforts) && profile.reasoning_efforts.length) {
    return profile.reasoning_efforts.filter(v => typeof v === "string" && v !== "");
  }
  return profile.reasoning_effort ? [profile.reasoning_effort] : [];
}

/** Whether a conversation's explicit effort is still valid for a profile. */
export function effortValidForProfile(effort, profile) {
  if (!effort) return true; // inherit is always valid
  return reasoningOptionsForProfile(profile).includes(effort);
}

/**
 * Normalize the settings' "max output tokens" input into the wire value.
 * Empty/blank or non-numeric means 0 = send no cap (provider default applies);
 * negatives clamp to 0; fractions truncate. Mirrors the server-side validation
 * in pgSaveProfile so the UI and API agree on what "不限制" means.
 */
export function normalizeMaxTokens(value) {
  const n = Number(value);
  if (!Number.isFinite(n)) return 0;
  return Math.max(0, Math.trunc(n));
}
