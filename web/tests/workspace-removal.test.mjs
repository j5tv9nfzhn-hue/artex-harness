import assert from "node:assert/strict";
import test from "node:test";
import { readdirSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { fileURLToPath } from "node:url";

const root = fileURLToPath(new URL("../src", import.meta.url));
const files = [];
const walk = (dir) => {
  for (const item of readdirSync(dir, { withFileTypes: true })) {
    const path = join(dir, item.name);
    if (item.isDirectory()) walk(path);
    else if (/\.(jsx|js|css)$/.test(item.name)) files.push(path);
  }
};
walk(root);

test("frontend has no workspace label or directory-selection affordance", () => {
  assert.ok(files.length > 0, "source tree was not scanned");
  for (const path of files) {
    const source = readFileSync(path, "utf8");
    assert.doesNotMatch(source, /工作区|project_dir|目录选择|改绑|绑定项目/, path);
    assert.doesNotMatch(source, /\/api\/tasks\/[^`"']*\/project/, path);
  }
});

test("workbench does not expose a project tab", () => {
  const workbench = readFileSync(join(root, "Workbench.jsx"), "utf8");
  assert.doesNotMatch(workbench, /key:\s*["']project["']/);
  assert.doesNotMatch(workbench, /ProjectPane/);
});
