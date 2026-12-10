import assert from "node:assert/strict";
import test from "node:test";
import { readdirSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { matchOption, nextOption, optionText } from "../src/lib/select.js";
import { modelLabel, providerDisplayName, providerLabel, providerList } from "../src/lib/providers.js";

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
test("providers keep their own labels and models keep provider-qualified labels", () => {
  const profiles = [
    { id: 1, provider_name: "主账号", format: "openai", base_url: "https://api.example/v1", model: "alpha", name: "模型 A" },
    { id: 4, format: "openai", base_url: "https://legacy.example/v1", model: "legacy" },
  ];
  assert.equal(modelLabel(profiles[0]), "主账号 · 模型 A");
  assert.equal(providerLabel(profiles[1]), "legacy.example");
  assert.equal(providerLabel({ format: "anthropic" }), "Anthropic");
  assert.equal(profiles[0].name, "模型 A");

  assert.equal(providerDisplayName({ name: "主账号", base_url: "https://api.example/v1" }), "主账号");
  assert.equal(providerDisplayName({ name: "", base_url: "https://legacy.example/v1" }), "legacy.example");
  assert.equal(providerDisplayName({ name: "", format: "anthropic" }), "Anthropic");

  // Empty providers are valid containers: the list shape is trusted as-is.
  const providers = [{ id: "7", name: "空供应商", models: [] }];
  assert.deepEqual(providerList({ providers }), providers);
  assert.throws(() => providerList({}), /供应商列表格式无效/);
});
test("all frontend selectors use the themed component instead of native dropdowns", () => {
  const root = fileURLToPath(new URL("../src", import.meta.url));
  const files = [];
  const walk = dir => { for (const item of readdirSync(dir, { withFileTypes: true })) { const path = join(dir, item.name); if (item.isDirectory()) walk(path); else if (/\.(jsx|js)$/.test(item.name)) files.push(path); } };
  walk(root);
  for (const path of files) assert.doesNotMatch(readFileSync(path, "utf8"), /<(select|option|datalist)\b/, path);
});
