import { hasReadingPosition, isAtBottom, reconcileFollowing, scrollMetrics, wheelIntent, touchIntent, USER_INTENT_TTL_MS } from "./scroll.js";

/** DOM follower shared by the React hook and browser fixtures. One at-bottom
 * frame is not evidence of stable layout; every pin yields to a real up gesture. */
export function createScrollFollower({ element, notify = () => {}, read = () => null, write = () => {},
  frame = requestAnimationFrame, cancelFrame = cancelAnimationFrame, now = () => performance.now(), warmTail = () => {} }) {
  let key = "", following = true, lastTop = 0, intent = { kind: "none", until: 0 };
  let handle = 0, generation = 0, widthUntil = 0, saved = null, touchY = null, content = false, position = null;
  const remember = (el) => {
    position = { scrollTop: el.scrollTop, atBottom: following, atTop: !following && el.scrollTop <= 0 };
    if (key && content) write(key, position);
  };
  // Cache the last committed position: a React key-change cleanup can already
  // see the NEXT conversation's DOM, which must not overwrite the old reader.
  const save = () => { if (key && content && position) write(key, position); };
  const cancel = () => { generation += 1; if (handle) cancelFrame(handle); handle = 0; };
  function gesture(kind) {
    if (kind === "none") return;
    intent = { kind, until: now() + USER_INTENT_TTL_MS };
    saved = null;
    if (kind === "away") {
      cancel(); following = false; notify(true);
      const el = element(); if (el) remember(el);
    }
  }
  function pin() {
    cancel();
    if (!following || !content) return;
    const own = generation, deadline = now() + 3000;
    let lastHeight = -1, stable = 0;
    warmTail();
    const initial = element(); if (initial) lastTop = initial.scrollTop;
    const tick = () => {
      if (own !== generation || !following) return;
      const el = element();
      if (!el) { handle = 0; return; }
      if (now() < widthUntil && now() < deadline) { handle = frame(tick); return; }
      el.scrollTop = el.scrollHeight;
      lastTop = el.scrollTop;
      stable = el.scrollHeight === lastHeight && isAtBottom(scrollMetrics(el), 1) ? stable + 1 : 0;
      lastHeight = el.scrollHeight;
      if (stable < 3 && now() < deadline) handle = frame(tick);
      else { handle = 0; notify(!isAtBottom(scrollMetrics(el))); remember(el); }
    };
    handle = frame(tick);
  }
  return {
    setKey(next) {
      if (key === next) return;
      save(); cancel(); key = next; lastTop = 0; content = false; position = null;
      intent = { kind: "none", until: 0 }; widthUntil = 0;
      const candidate = read(key);
      saved = hasReadingPosition(candidate) ? candidate : null;
      following = !saved;
      notify(!following);
    },
    contentChanged(hasContent) {
      content = hasContent;
      const el = element();
      if (!el) return;
      if (!content) { cancel(); el.scrollTop = 0; lastTop = 0; return; }
      if (saved && !following) {
        const target = saved; cancel(); const own = generation, deadline = now() + 3000;
        let stable = 0, height = -1;
        const restore = () => {
          if (own !== generation || saved !== target) return;
          const sc = element(); if (!sc) { handle = 0; return; }
          stable = sc.scrollHeight === height ? stable + 1 : 0;
          height = sc.scrollHeight;
          sc.scrollTop = Math.min(target.scrollTop, Math.max(0, sc.scrollHeight - sc.clientHeight));
          lastTop = sc.scrollTop;
          if (stable < 3 && now() < deadline) handle = frame(restore);
          else { handle = 0; saved = null; remember(sc); }
        };
        handle = frame(restore);
      } else if (following) pin();
    },
    widthChanged() { widthUntil = now() + 250; if (following) pin(); },
    // Explicit activity navigation is a reading position, never a bottom pin.
    detach() {
      cancel(); saved = null; following = false; intent = { kind: "none", until: 0 }; notify(true);
      const el = element(); if (el) { lastTop = el.scrollTop; remember(el); }
    },
    jump() { saved = null; following = true; intent = { kind: "none", until: 0 }; notify(false); pin(); },
    onWheel(event) { gesture(wheelIntent(event.deltaY)); },
    onTouchStart(event) { touchY = event.touches?.[0]?.clientY ?? null; },
    onTouchMove(event) {
      const y = event.touches?.[0]?.clientY;
      if (touchY != null && y != null) gesture(touchIntent(touchY, y));
      touchY = y ?? null;
    },
    onPointerDown(event) {
      if (event?.target && event.target !== event.currentTarget) return;
      // Scrollbar dragging has no wheel event; cancel an in-flight pin before
      // it can fight the thumb. Ordinary clicks only leave a short intent hint.
      cancel(); intent = { kind: "toward", until: now() + USER_INTENT_TTL_MS };
    },
    onKeyDown(event) {
      if (/^(INPUT|TEXTAREA|SELECT|BUTTON|A)$/.test(event.target?.tagName || "") || event.target?.isContentEditable) return;
      if (["ArrowUp", "PageUp", "Home"].includes(event.key) || (event.key === " " && event.shiftKey)) gesture("away");
      else if (["ArrowDown", "PageDown", "End", " "].includes(event.key)) gesture("toward");
    },
    onScroll() {
      const el = element(); if (!el) return;
      if (Math.abs(el.scrollTop - lastTop) < 1) return;
      following = reconcileFollowing({ following, metrics: scrollMetrics(el), lastObservedScrollTop: lastTop,
        intent, now: now(), widthChanging: now() < widthUntil, restoring: !!saved });
      lastTop = el.scrollTop;
      if (saved || now() < widthUntil || intent.until <= now()) return;
      if (!following) cancel();
      notify(!following); remember(el);
    },
    dispose() { save(); cancel(); },
    isFollowing: () => following,
  };
}
