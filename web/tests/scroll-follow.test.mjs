import test from "node:test";
import assert from "node:assert/strict";
import { createScrollFollower } from "../src/lib/scroll-follow.js";

function fixture() {
  const frames = new Map(), memory = new Map(), seen = [];
  let serial = 0, time = 1000, top = 0;
  const el = { clientHeight: 100, scrollHeight: 1000,
    get scrollTop() { return top; },
    set scrollTop(value) { top = Math.max(0, Math.min(value, this.scrollHeight - this.clientHeight)); },
  };
  const follower = createScrollFollower({ element: () => el, notify: value => seen.push(value),
    frame(fn) { frames.set(++serial, fn); return serial; }, cancelFrame(id) { frames.delete(id); }, now: () => time,
    read: key => memory.get(key), write: (key, value) => memory.set(key, value),
  });
  function tick(growth = 0) { el.scrollHeight += growth; const batch = [...frames.values()]; frames.clear(); time += 16; batch.forEach(fn => fn()); }
  function drain() { for (let i = 0; frames.size && i < 220; i++) tick(); assert.equal(frames.size, 0); }
  return { el, follower, frames, memory, seen, tick, drain };
}

test("explicit activity navigation detaches and ignores later live growth", () => {
  const h = fixture(); h.follower.setKey("conv:1"); h.follower.contentChanged(true); h.tick();
  h.el.scrollTop = 250; h.follower.detach();
  assert.equal(h.frames.size, 0); assert.equal(h.follower.isFollowing(), false);
  h.follower.contentChanged(true); h.tick(800);
  assert.equal(h.el.scrollTop, 250);
  assert.equal(h.memory.get("conv:1").atBottom, false);
});

test("jump waits for stable height across frames, including growth after an at-bottom frame", () => {
  const h = fixture(); h.follower.setKey("conv:1"); h.follower.contentChanged(true);
  h.tick(); assert.equal(h.el.scrollTop, 900); assert.equal(h.frames.size, 1);
  h.tick(300); assert.equal(h.el.scrollTop, 1200); assert.equal(h.frames.size, 1);
  h.drain(); assert.equal(h.el.scrollTop, 1200);
});

test("upward intent immediately cancels a pin before any scroll event", () => {
  const h = fixture(); h.follower.setKey("conv:1"); h.follower.contentChanged(true); h.tick();
  h.follower.onWheel({ deltaY: -20 });
  assert.equal(h.follower.isFollowing(), false); assert.equal(h.frames.size, 0);
  h.el.scrollTop = 600; h.follower.onScroll();
  h.follower.contentChanged(true); h.tick(500);
  assert.equal(h.el.scrollTop, 600);
  assert.equal(h.memory.get("conv:1").atBottom, false);
});

test("programmatic and virtual measurement echoes do not re-arm detached following", () => {
  const h = fixture(); h.follower.setKey("conv:1"); h.follower.contentChanged(true); h.drain();
  h.follower.onWheel({ deltaY: -30 }); h.el.scrollTop = 500; h.follower.onScroll();
  // Even an echo at bottom is not downward user intent.
  h.el.scrollTop = 900; h.follower.onScroll();
  assert.equal(h.follower.isFollowing(), false);
  h.follower.onWheel({ deltaY: 20 }); h.el.scrollTop = 899; h.follower.onScroll();
  assert.equal(h.follower.isFollowing(), true);
});

test("switching keys preserves the last reading position even if the DOM already changed", () => {
  const h = fixture(); h.follower.setKey("conv:old"); h.follower.contentChanged(true); h.drain();
  h.follower.onWheel({ deltaY: -20 }); h.el.scrollTop = 450; h.follower.onScroll();
  h.el.scrollTop = 0; // New conversation has committed before effect cleanup.
  h.follower.dispose(); h.follower.setKey("conv:new");
  assert.equal(h.memory.get("conv:old").scrollTop, 450);
  h.follower.contentChanged(true); h.drain();
  h.follower.setKey("conv:old"); h.follower.contentChanged(true); h.drain();
  assert.equal(h.el.scrollTop, 450); assert.equal(h.follower.isFollowing(), false);
});

test("a saved bottom lock restores the latest bottom, not the old numeric offset", () => {
  const h = fixture(); h.memory.set("conv:1", { scrollTop: 200, atBottom: true });
  h.follower.setKey("conv:1"); h.follower.contentChanged(true); h.drain();
  assert.equal(h.el.scrollTop, 900); assert.equal(h.follower.isFollowing(), true);
});

test("width reflow suspends a follow pin and never re-arms a detached reader", () => {
  const h = fixture(); h.follower.setKey("conv:1"); h.follower.contentChanged(true); h.drain();
  h.follower.widthChanged(); h.tick(200); assert.equal(h.el.scrollTop, 900);
  h.drain(); assert.equal(h.el.scrollTop, 1100);
  h.follower.onWheel({ deltaY: -30 }); h.el.scrollTop = 500; h.follower.onScroll();
  h.follower.widthChanged(); h.tick(100); h.drain(); assert.equal(h.el.scrollTop, 500);
});

test("clicking a child disclosure does not create scrollbar-drag intent", () => {
  const h = fixture(); h.follower.setKey("conv:1"); h.follower.contentChanged(true); h.tick();
  h.follower.onPointerDown({ target: { tagName: "BUTTON" }, currentTarget: h.el });
  h.el.scrollTop = 500; h.follower.onScroll();
  assert.equal(h.follower.isFollowing(), true);
  h.drain(); assert.equal(h.el.scrollTop, 900);
});

test("keyboard reading and scrollbar pointer input can cancel a pending jump", () => {
  const h = fixture(); h.follower.setKey("conv:1"); h.follower.contentChanged(true); h.tick();
  h.follower.onKeyDown({ key: "PageUp", target: { tagName: "DIV" } });
  assert.equal(h.frames.size, 0); assert.equal(h.follower.isFollowing(), false);
  h.follower.jump(); h.follower.onPointerDown();
  h.el.scrollTop = 400; h.follower.onScroll(); h.drain();
  assert.equal(h.el.scrollTop, 400); assert.equal(h.follower.isFollowing(), false);
});
