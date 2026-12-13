import assert from "node:assert/strict";
import test from "node:test";
import { bindFindingTraffic, TRAFFIC_ROLES } from "../src/lib/finding-traffic.js";

test("binding sends only the server TrafficRef fields and returns the new version", async () => {
  const response = await bindFindingTraffic("12", [{ traffic_id: "real-1", role: "proof", note: "observed", label: "not wire data" }], {
    fetcher: async (url, options) => {
      assert.equal(url, "/api/exploration/findings/12/traffic");
      assert.equal(options.method, "POST");
      assert.deepEqual(JSON.parse(options.body), { traffic_refs: [{ traffic_id: "real-1", role: "proof", note: "observed" }] });
      return Response.json({ finding_id: "12", version: 3, bindings: [{ id: "4" }] });
    },
  });
  assert.equal(response.version, 3);
  assert.equal(response.bindings.length, 1);
  assert.deepEqual(TRAFFIC_ROLES.map(item => item.value), ["baseline", "proof", "verification", "supporting"]);
});

test("binding errors retain the server reason and permit an explicit retry", async () => {
  const refs = [{ traffic_id: "deleted", role: "supporting", note: "" }];
  await assert.rejects(bindFindingTraffic("12", refs, { fetcher: async () => Response.json({ error: "来源流量已删除" }, { status: 422 }) }), /来源流量已删除/);
  const retried = await bindFindingTraffic("12", refs, { fetcher: async () => Response.json({ version: 4, bindings: [] }) });
  assert.equal(retried.version, 4);
  assert.throws(() => bindFindingTraffic("12", []), /请先选择/);
});
