/**
 * Expanded/collapsed state for virtualized process rows.
 *
 * The array virtualizer unmounts rows that leave the viewport; local `useState`
 * would forget a detail the operator just opened. This store is renderer-local,
 * keyed by row identity, and remembers whether the operator ever chose a state
 * so automatic defaults (running vs finished) cannot overwrite that choice.
 */

const state = new Map();
const LIMIT = 800;

export function peekDisclosure(key) {
  if (!key) return null;
  return state.get(key) || null;
}

export function setDisclosure(key, open, { user = true } = {}) {
  if (!key) return;
  state.delete(key);
  state.set(key, { open: !!open, user: !!user });
  while (state.size > LIMIT) {
    state.delete(state.keys().next().value);
  }
}

export function clearDisclosures() {
  state.clear();
}
