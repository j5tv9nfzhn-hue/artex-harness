import { useCallback, useLayoutEffect, useRef } from "react";

/**
 * Bottom-follow for a bounded inner scroller (expanded process group, reasoning
 * body). The outer transcript owns the page position; this only keeps the latest
 * line visible inside the group while the operator has not scrolled away.
 *
 * A collapsed group resets to following, and re-opening starts at the newest
 * item, matching the "expand -> latest activity" expectation.
 */
export function useInnerFollow(active, version) {
  const ref = useRef(null);
  const followingRef = useRef(true);
  const lastScrollTopRef = useRef(0);

  const sync = useCallback(() => {
    const el = ref.current;
    if (!el) return;
    if (followingRef.current) {
      el.scrollTop = el.scrollHeight;
      lastScrollTopRef.current = el.scrollTop;
    }
  }, []);

  useLayoutEffect(() => {
    if (!active) {
      followingRef.current = true;
      lastScrollTopRef.current = 0;
      return;
    }
    sync();
    const el = ref.current;
    if (!el || typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(sync);
    observer.observe(el);
    if (el.firstElementChild) observer.observe(el.firstElementChild);
    return () => observer.disconnect();
  }, [active, sync]);

  useLayoutEffect(() => {
    if (active) sync();
  }, [active, version, sync]);

  const onScroll = useCallback(() => {
    const el = ref.current;
    if (!el) return;
    const top = el.scrollTop;
    if (top === lastScrollTopRef.current) return;
    followingRef.current = el.scrollHeight - el.clientHeight - top <= 2;
    lastScrollTopRef.current = top;
  }, []);

  return { ref, onScroll };
}
