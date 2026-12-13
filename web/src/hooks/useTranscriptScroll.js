import { useCallback, useLayoutEffect, useMemo, useRef, useState } from "react";
import { createScrollFollower } from "../lib/scroll-follow.js";
import { readScrollMemory, writeScrollMemory } from "../lib/scroll.js";

export function useTranscriptScroll({ scroller, contentRef, scrollKey, version, count, virtualizer, active = true }) {
  const [showJump, setShowJump] = useState(false);
  const latest = useRef({ count, virtualizer });
  latest.current = { count, virtualizer };
  const follower = useMemo(() => createScrollFollower({
    element: () => scroller.current,
    notify: setShowJump,
    read: readScrollMemory, write: writeScrollMemory,
    warmTail: () => {
      const value = latest.current;
      if (value.count) value.virtualizer.scrollToIndex(value.count - 1, { align: "end" });
    },
  }), [scroller]);
  useLayoutEffect(() => {
    if (!active) return;
    follower.setKey(scrollKey);
    return () => { follower.dispose(); follower.setKey(""); };
  }, [follower, scrollKey, active]);
  useLayoutEffect(() => { if (active) follower.contentChanged(count > 0); }, [follower, scrollKey, count, version, active]);
  useLayoutEffect(() => {
    const el = scroller.current;
    if (!active || !el || typeof ResizeObserver === "undefined") return;
    let width = el.clientWidth;
    const observer = new ResizeObserver(() => {
      if (el.clientWidth !== width) { width = el.clientWidth; follower.widthChanged(); }
      else if (latest.current.count > 0) follower.contentChanged(true);
    });
    observer.observe(el);
    if (contentRef?.current) observer.observe(contentRef.current);
    return () => observer.disconnect();
  }, [follower, scroller, contentRef, scrollKey, count > 0, active]);
  const jumpToBottom = useCallback(() => follower.jump(), [follower]);
  const detachForLocation = useCallback(() => follower.detach(), [follower]);
  return { showJump, jumpToBottom, detachForLocation, onStreamScroll: follower.onScroll, onStreamWheel: follower.onWheel,
    onStreamTouchStart: follower.onTouchStart, onStreamTouchMove: follower.onTouchMove,
    onStreamPointerDown: follower.onPointerDown, onStreamKeyDown: follower.onKeyDown };
}
