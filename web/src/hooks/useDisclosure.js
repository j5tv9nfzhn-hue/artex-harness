import { useCallback, useEffect, useRef, useState } from "react";
import { peekDisclosure, setDisclosure } from "../lib/disclosure.js";

/**
 * Disclosure state shared across virtual unmounts.
 *
 * `defaultOpen` changes are applied only until the operator toggles the row;
 * after that the stored choice wins, so a turn finishing cannot collapse a
 * detail the operator opened (and a new turn cannot re-open history).
 */
export function useDisclosure(key, defaultOpen = false) {
  const [open, setOpenState] = useState(() => {
    const saved = peekDisclosure(key);
    return saved ? saved.open : defaultOpen;
  });
  const openRef = useRef(open);
  openRef.current = open;
  const keyRef = useRef(key);

  useEffect(() => {
    if (keyRef.current !== key) {
      keyRef.current = key;
      const saved = peekDisclosure(key);
      const next = saved ? saved.open : defaultOpen;
      openRef.current = next;
      setOpenState(next);
      return;
    }
    const saved = peekDisclosure(key);
    if (saved?.user) return;
    openRef.current = defaultOpen;
    setOpenState(defaultOpen);
  }, [key, defaultOpen]);

  const setOpen = useCallback((next, options = {}) => {
    const value = typeof next === "function" ? next(openRef.current) : next;
    openRef.current = value;
    setOpenState(value);
    setDisclosure(key, value, options);
  }, [key]);

  const userInteracted = useCallback(() => peekDisclosure(key)?.user === true, [key]);

  return [open, setOpen, userInteracted];
}
