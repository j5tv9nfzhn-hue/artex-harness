import { forwardRef, useEffect, useId, useLayoutEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { Check, ChevronDown } from "lucide-react";
import { matchOption, nextOption, optionText } from "./lib/select.js";

/** One themed listbox for form fields, filters and compact composer controls. */
const ThemeSelect = forwardRef(function ThemeSelect({ options = [], value, onValueChange, disabled = false,
  placeholder = "请选择", children, className = "", style, id: suppliedId, name, onKeyDown, onClick,
  "aria-label": ariaLabel, ...rest }, forwardedRef) {
  const generated = useId();
  const id = suppliedId || `select-${generated}`;
  const listId = `${id}-list`;
  const trigger = useRef(null), popup = useRef(null);
  const [open, setOpen] = useState(false);
  const [active, setActive] = useState(-1);
  const [position, setPosition] = useState({ visibility: "hidden" });
  const typeahead = useRef({ query: "", time: 0 });
  const selected = options.findIndex(option => String(option.value) === String(value));
  const selectedLabel = selected >= 0 ? options[selected].label : undefined;
  const label = children ?? selectedLabel ?? placeholder;
  const enabled = !disabled && options.some(option => !option.disabled);
  const close = (restore = true) => { setOpen(false); if (restore) trigger.current?.focus(); };
  const choose = index => {
    const option = options[index];
    if (!option || option.disabled) return;
    close();
    if (String(value) !== String(option.value)) onValueChange?.(String(option.value));
  };
  const show = (last = false) => {
    if (!enabled) return;
    setActive(selected >= 0 && !options[selected].disabled ? selected : nextOption(options, last ? 0 : -1, last ? -1 : 1));
    setOpen(true);
  };

  useEffect(() => { if (!enabled) setOpen(false); }, [enabled]);
  useLayoutEffect(() => {
    if (!open || !popup.current) return;
    const measure = () => {
      const rect = trigger.current.getBoundingClientRect();
      const below = innerHeight - rect.bottom - 12, above = rect.top - 12;
      const up = below < 180 && above > below;
      const maxHeight = Math.max(48, Math.min(300, up ? above : below));
      const width = Math.min(innerWidth - 16, Math.max(rect.width, 200));
      setPosition({ position: "fixed", width, maxHeight, left: Math.max(8, Math.min(rect.left, innerWidth - width - 8)),
        ...(up ? { bottom: innerHeight - rect.top + 5 } : { top: rect.bottom + 5 }) });
    };
    measure(); popup.current.focus({ preventScroll: true });
    const outside = event => {
      if (!popup.current?.contains(event.target) && !trigger.current?.contains(event.target)) close(false);
    };
    const scroll = event => { if (!popup.current?.contains(event.target)) measure(); };
    document.addEventListener("pointerdown", outside, true);
    window.addEventListener("resize", measure);
    document.addEventListener("scroll", scroll, true);
    return () => {
      document.removeEventListener("pointerdown", outside, true);
      window.removeEventListener("resize", measure);
      document.removeEventListener("scroll", scroll, true);
    };
  }, [open]);
  useLayoutEffect(() => {
    if (!open) return;
    if (!options[active] || options[active].disabled) setActive(nextOption(options, -1, 1));
    popup.current?.querySelector(`[data-index="${active}"]`)?.scrollIntoView({ block: "nearest" });
  }, [open, active, options]);

  const keys = event => {
    if (event.isComposing || event.ctrlKey || event.metaKey) return;
    const key = event.key;
    if (key === "Tab" && open) { close(); return; }
    if (key === "Escape" && open) { event.preventDefault(); event.stopPropagation(); close(); return; }
    if (["ArrowDown", "ArrowUp", "Home", "End", "Enter", " "].includes(key)) {
      event.preventDefault(); event.stopPropagation();
      if (!open) { show(key === "ArrowUp" || key === "End"); return; }
      if (key === "Enter" || key === " ") { choose(active); return; }
      if (key === "Home") setActive(nextOption(options, -1, 1));
      else if (key === "End") setActive(nextOption(options, 0, -1));
      else setActive(index => nextOption(options, index, key === "ArrowDown" ? 1 : -1));
      return;
    }
    if (key.length === 1 && !event.altKey) {
      event.preventDefault(); event.stopPropagation();
      const previous = typeahead.current;
      const query = Date.now() - previous.time < 650 ? previous.query + key : key;
      typeahead.current = { query, time: Date.now() };
      let index = matchOption(options, query, active);
      if (index < 0) index = matchOption(options, key, active);
      if (index >= 0) { setActive(index); setOpen(true); }
    }
  };

  return <>
    <button {...rest} id={id} ref={node => { trigger.current = node; if (typeof forwardedRef === "function") forwardedRef(node); else if (forwardedRef) forwardedRef.current = node; }}
      type="button" role="combobox" aria-haspopup="listbox" aria-expanded={open} aria-controls={open ? listId : undefined}
      aria-label={ariaLabel || undefined} disabled={!enabled} className={`theme-select ${className}`} style={style}
      title={rest.title || optionText(label)} data-state={open ? "open" : "closed"}
      onClick={event => { onClick?.(event); if (event.defaultPrevented) return; event.stopPropagation(); if (open) close(); else show(); }}
      onKeyDown={event => { onKeyDown?.(event); if (!event.defaultPrevented) keys(event); }}>
      <span className="theme-select__value">{label}</span><ChevronDown size={14} className="theme-select__chevron" aria-hidden="true" />
    </button>
    {name ? <input type="hidden" name={name} value={value ?? ""} disabled={disabled} /> : null}
    {open && enabled ? createPortal(
      <div ref={popup} id={listId} role="listbox" tabIndex={-1} aria-label={ariaLabel || optionText(label) || "选项"}
        aria-activedescendant={active >= 0 ? `${listId}-${active}` : undefined} data-select-owner={id}
        className="theme-select-popup" style={position} onKeyDown={keys} onClick={event => event.stopPropagation()}>
        {options.map((option, index) => <div key={String(option.value)} id={`${listId}-${index}`} role="option" aria-selected={index === selected}
          aria-disabled={option.disabled || undefined} data-index={index} data-active={index === active || undefined}
          className="theme-select-option" onPointerMove={() => { if (!option.disabled) setActive(index); }}
          onClick={event => { event.stopPropagation(); choose(index); }}>
          <span className="theme-select-option__check">{index === selected ? <Check size={14} aria-hidden="true" /> : null}</span>
          <span className="theme-select-option__label">{option.label}</span>
        </div>)}
      </div>, document.body) : null}
  </>;
});
export default ThemeSelect;
