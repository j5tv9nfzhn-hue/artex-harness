import assert from "node:assert/strict";
import test from "node:test";
import { looksLikeTaskIntent } from "../src/lib/subagentOpening.js";

test("task-like instructions with verb + target match", () => {
  assert.equal(looksLikeTaskIntent("对 192.168.1.10 这个站点做一次全面渗透测试"), true);
  assert.equal(looksLikeTaskIntent("扫描一下 example.com 的开放端口并枚举接口"), true);
  assert.equal(looksLikeTaskIntent("帮我侦察目标域名 api.internal 的子域名"), true);
});

test("casual chat and bare questions do not match", () => {
  assert.equal(looksLikeTaskIntent("明天测试一下这个新功能有没有问题"), false);
  assert.equal(looksLikeTaskIntent("你好，今天天气怎么样"), false);
  assert.equal(looksLikeTaskIntent("扫描这个文件有什么内容"), false);
  assert.equal(looksLikeTaskIntent("测试一下这个接口返回是否正常"), false);
  assert.equal(looksLikeTaskIntent(""), false);
  assert.equal(looksLikeTaskIntent(null), false);
  assert.equal(looksLikeTaskIntent(undefined), false);
});
