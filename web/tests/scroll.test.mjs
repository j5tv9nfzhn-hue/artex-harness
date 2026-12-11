import test from "node:test";
import assert from "node:assert/strict";
import {
  clearScrollMemory,
  hasReadingPosition,
  isAtBottom,
  readScrollMemory,
  reconcileFollowing,
  touchIntent,
  wheelIntent,
  writeScrollMemory,
} from "../src/lib/scroll.js";

const metrics = (scrollTop, clientHeight = 100, scrollHeight = 1000) => ({
  scrollTop, clientHeight, scrollHeight,
});

test("bottom detection uses the shared epsilon", () => {
  assert.equal(isAtBottom(metrics(900)), true);
  assert.equal(isAtBottom(metrics(876)), true);
  assert.equal(isAtBottom(metrics(875)), false);
  assert.equal(isAtBottom(metrics(500)), false);
});

test("wheel and touch directions map to scroll intent", () => {
  assert.equal(wheelIntent(-4), "away");
  assert.equal(wheelIntent(4), "toward");
  assert.equal(wheelIntent(0), "none");
  assert.equal(touchIntent(10, 20), "away");
  assert.equal(touchIntent(20, 10), "toward");
  assert.equal(touchIntent(10, 10), "none");
});

test("an upward gesture detaches before the scroll event arrives", () => {
  const next = reconcileFollowing({
    following: true,
    metrics: metrics(900),
    lastObservedScrollTop: 900,
    intent: { kind: "away", until: 2000 },
    now: 1000,
  });
  assert.equal(next, false);
});

test("layout/measurement commits do not steal following", () => {
  const keep = reconcileFollowing({
    following: true,
    metrics: metrics(300),
    lastObservedScrollTop: 900,
    intent: { kind: "none", until: 0 },
    now: 1000,
  });
  assert.equal(keep, true);
});

test("downward input only re-arms at the bottom", () => {
  const atBottom = reconcileFollowing({
    following: false,
    metrics: metrics(900),
    lastObservedScrollTop: 900,
    intent: { kind: "toward", until: 2000 },
    now: 1000,
  });
  assert.equal(atBottom, true);
  const above = reconcileFollowing({
    following: false,
    metrics: metrics(500),
    lastObservedScrollTop: 700,
    intent: { kind: "toward", until: 2000 },
    now: 1000,
  });
  assert.equal(above, false);
});

test("an expired intent is ignored", () => {
  const next = reconcileFollowing({
    following: true,
    metrics: metrics(500),
    lastObservedScrollTop: 500,
    intent: { kind: "away", until: 500 },
    now: 1000,
  });
  assert.equal(next, true);
});

test("width changes and restore windows keep the current right", () => {
  for (const extra of [{ widthChanging: true }, { restoring: true }]) {
    assert.equal(reconcileFollowing({
      following: true,
      metrics: metrics(100),
      lastObservedScrollTop: 900,
      intent: { kind: "away", until: 2000 },
      now: 1000,
      ...extra,
    }), true);
  }
});

test("scroll memory is renderer-local and bounded per key", () => {
  clearScrollMemory();
  writeScrollMemory("conv:1", { scrollTop: 120, atBottom: false });
  assert.deepEqual(readScrollMemory("conv:1")?.scrollTop, 120);
  assert.deepEqual(readScrollMemory("conv:1")?.atBottom, false);
  writeScrollMemory("conv:1", { scrollTop: 0, atBottom: true });
  assert.equal(readScrollMemory("conv:1")?.atBottom, true);
  assert.equal(readScrollMemory("missing"), null);
  clearScrollMemory();
});

test("only a real top reading position survives a conversation switch", () => {
  clearScrollMemory();
  writeScrollMemory("conv:top", { scrollTop: 0, atBottom: false, atTop: true });
  assert.equal(hasReadingPosition(readScrollMemory("conv:top")), true);
  writeScrollMemory("conv:zero", { scrollTop: 0, atBottom: false });
  assert.equal(hasReadingPosition(readScrollMemory("conv:zero")), false);
  writeScrollMemory("conv:bottom", { scrollTop: 900, atBottom: true, atTop: false });
  assert.equal(hasReadingPosition(readScrollMemory("conv:bottom")), false);
  writeScrollMemory("conv:middle", { scrollTop: 120, atBottom: false });
  assert.equal(hasReadingPosition(readScrollMemory("conv:middle")), true);
  clearScrollMemory();
});
