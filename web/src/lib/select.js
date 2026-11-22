export function optionText(label) {
  if (typeof label === "string" || typeof label === "number") return String(label);
  if (Array.isArray(label)) return label.map(optionText).join("");
  return label?.props?.children != null ? optionText(label.props.children) : "";
}

export function nextOption(options, current, direction) {
  if (!options.length || options.every(option => option.disabled)) return -1;
  for (let step = 1; step <= options.length; step++) {
    const index = ((current + direction * step) % options.length + options.length) % options.length;
    if (!options[index].disabled) return index;
  }
  return -1;
}

export function matchOption(options, query, start = -1) {
  const normalized = query.toLocaleLowerCase();
  for (let step = 1; step <= options.length; step++) {
    const index = (start + step + options.length) % options.length;
    if (!options[index].disabled && optionText(options[index].label).toLocaleLowerCase().startsWith(normalized)) return index;
  }
  return -1;
}
