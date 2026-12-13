import { useLayoutEffect, useMemo, useRef } from "react";
import { createScrollFollower } from "../lib/scroll-follow.js";
import { readScrollMemory, writeScrollMemory } from "../lib/scroll.js";

/** Bounded process output uses the same user-intent rules as the outer stream.
 * A virtual remount or fold/reopen restores its own reading position instead
 * of stealing the outer transcript's position. */
export function useInnerFollow(active, version, key = "") {
  const ref = useRef(null);
  const identity = key ? `inner:${key}` : "";
  const follower = useMemo(() => createScrollFollower({
    element: () => ref.current,
    read: readScrollMemory, write: writeScrollMemory,
  }), []);
  useLayoutEffect(() => {
    follower.setKey(identity);
    if (!active) {
      follower.dispose();
      // A new key resets local follow intent without destroying other rows.
      follower.setKey("");
      return;
    }
    follower.contentChanged(true);
    const el = ref.current;
    // scrollIntoView can move both nested process scrollers. Explicit navigation
    // cancels their pending bottom pins too, without manufacturing user input.
    const located = () => follower.detach();
    el?.addEventListener("artex:activity-locate", located);
    let observer;
    if (el && typeof ResizeObserver !== "undefined") {
      observer = new ResizeObserver(() => follower.contentChanged(true));
      observer.observe(el);
      if (el.firstElementChild) observer.observe(el.firstElementChild);
    }
    return () => { el?.removeEventListener("artex:activity-locate", located); observer?.disconnect(); follower.dispose(); };
  }, [active, identity, follower]);
  useLayoutEffect(() => { if (active) follower.contentChanged(true); }, [active, version, follower]);
  return { ref, onScroll: follower.onScroll,
    onWheel: event => { event.stopPropagation(); follower.onWheel(event); },
    onTouchStart: event => { event.stopPropagation(); follower.onTouchStart(event); },
    onTouchMove: event => { event.stopPropagation(); follower.onTouchMove(event); },
    onPointerDown: event => { event.stopPropagation(); follower.onPointerDown(event); },
    onKeyDown: event => { event.stopPropagation(); follower.onKeyDown(event); } };
}
