import assert from "node:assert/strict";
import test from "node:test";
import { readdirSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { matchOption, nextOption, optionText } from "../src/lib/select.js";
import { groupProviders, modelLabel, providerLabel } from "../src/lib/providers.js";

const options = [{ value: "a", label: "Alpha" }, { value: "b", label: "Beta", disabled: true }, { value: "c", label: "Charlie" }];
test("select navigation skips disabled options and wraps in both directions", () => {
  assert.equal(nextOption(options, -1, 1), 0);
  assert.equal(nextOption(options, 0, 1), 2);
  assert.equal(nextOption(options, 2, 1), 0);
  assert.equal(nextOption(options, 0, -1), 2);
  assert.equal(nextOption([], -1, 1), -1);
  assert.equal(nextOption([{ disabled: true }], 0, 1), -1);
});
test("typeahead matches labels and skips disabled options", () => {
  assert.equal(matchOption(options, "ch"), 2);
  assert.equal(matchOption(options, "BE"), -1);
  assert.equal(matchOption(options, "missing"), -1);
  assert.equal(optionText(["模型", { props: { children: [" · ", "高"] } }]), "模型 · 高");
});
test("provider grouping respects custom names without overwriting model names", () => {
  const profiles = [
    { id: 1, provider_name: "主账号", format: "openai", base_url: "https://api.example/v1", model: "alpha", name: "模型 A" },
    { id: 2, provider_name: "备用账号", format: "openai", base_url: "https://api.example/v1", model: "alpha" },
    { id: 3, provider_name: "主账号", format: "openai", base_url: "https://api.example/v1", model: "beta" },
    { id: 4, format: "openai", base_url: "https://legacy.example/v1", model: "legacy" },
  ];
  const groups = groupProviders(profiles);
  assert.equal(groups.length, 3);
  assert.deepEqual(groups[0].models.map(p => p.id), [1, 3]);
  assert.equal(modelLabel(profiles[0]), "主账号 · 模型 A");
  assert.equal(providerLabel(profiles[3]), "legacy.example");
  assert.equal(providerLabel({ format: "anthropic" }), "Anthropic");
  assert.equal(profiles[0].name, "模型 A");
});
test("all frontend selectors use the themed component instead of native dropdowns", () => {
  const root = fileURLToPath(new URL("../src", import.meta.url));
  const files = [];
  const walk = dir => { for (const item of readdirSync(dir, { withFileTypes: true })) { const path = join(dir, item.name); if (item.isDirectory()) walk(path); else if (/\.(jsx|js)$/.test(item.name)) files.push(path); } };
  walk(root);
  for (const path of files) assert.doesNotMatch(readFileSync(path, "utf8"), /<(select|option|datalist)\b/, path);
});
