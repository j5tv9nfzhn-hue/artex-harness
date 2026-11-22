import { useLayoutEffect, useRef } from "react";

const stack = [];
let originalOverflow = "";
const selector = 'button:not(:disabled), a[href], input:not(:disabled), select:not(:disabled), textarea:not(:disabled), [tabindex]:not([tabindex="-1"])';
const focusable = root => [...root.querySelectorAll(selector)].filter(el => !el.closest('[inert]') && el.getClientRects().length > 0 && getComputedStyle(el).visibility !== "hidden");

/** Topmost modal owns focus and Escape; nested dialogs restore their invoker. */
export function useModalFocus(ref, active, onClose) {
  const close = useRef(onClose);
  close.current = onClose;
  useLayoutEffect(() => {
    if (!active || !ref.current) return;
    const node = ref.current;
    const previous = document.activeElement;
    const token = {};
    if (!stack.length) { originalOverflow = document.body.style.overflow; document.body.style.overflow = "hidden"; }
    stack.push(token);
    const top = () => stack.at(-1) === token;
    const first = () => (node.querySelector('[autofocus]') || focusable(node)[0] || node).focus();
    const ownedSelect = target => {
      const panel = target.closest?.('[data-select-owner]');
      return panel && node.contains(document.getElementById(panel.dataset.selectOwner));
    };
    first();
    const onKey = (e) => {
      if (!top() || e.isComposing || e.defaultPrevented) return;
      // Menus are portaled out of the dialog; they own their first Escape.
      if (e.target.closest?.('[role="menu"]') || ownedSelect(e.target)) return;
      if (e.key === "Escape") { e.preventDefault(); e.stopPropagation(); close.current?.(); return; }
      if (e.key !== "Tab") return;
      const elements = focusable(node);
      const firstEl = elements[0], lastEl = elements.at(-1);
      if (!firstEl) { e.preventDefault(); node.focus(); return; }
      if (e.shiftKey && (document.activeElement === firstEl || !node.contains(document.activeElement))) { e.preventDefault(); lastEl.focus(); }
      else if (!e.shiftKey && (document.activeElement === lastEl || !node.contains(document.activeElement))) { e.preventDefault(); firstEl.focus(); }
    };
    const onFocus = (e) => {
      if (top() && !node.contains(e.target) && !e.target.closest?.('[role="menu"]') && !ownedSelect(e.target)) first();
    };
    document.addEventListener("keydown", onKey, true);
    document.addEventListener("focusin", onFocus);
    return () => {
      document.removeEventListener("keydown", onKey, true);
      document.removeEventListener("focusin", onFocus);
      stack.splice(stack.indexOf(token), 1);
      if (!stack.length) document.body.style.overflow = originalOverflow;
      if (previous?.isConnected) previous.focus();
    };
  }, [active, ref]);
}
