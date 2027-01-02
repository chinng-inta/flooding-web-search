// 画面の部品。子の文字列は文字として入り、HTMLにはならない。
export function h(tag, attributes = {}, ...children) {
  const node = document.createElement(tag);
  for (const [name, value] of Object.entries(attributes)) {
    if (value === undefined || value === null || value === false) continue;
    if (name === 'value' && tag === 'input') node.value = value;
    else node.setAttribute(name, value === true ? '' : value);
  }
  node.append(...children.filter((c) => c !== null && c !== undefined && c !== ''));
  return node;
}
export const fill = (node, ...children) => node.replaceChildren(...children.filter((c) => c !== null && c !== undefined && c !== ''));
export function button(text, kind, action) {
  const b = h('button', { type: 'button', class: kind || undefined }, text);
  b.addEventListener('click', action);
  return b;
}
export const field = (text, control, hint) => h('label', { class: 'field' }, text, hint ? h('span', { class: 'hint' }, hint) : null, control);
export function check(text, on, change) {
  const input = h('input', { type: 'checkbox', checked: on });
  const label = h('label', { class: 'check' }, input, h('span', {}, text));
  label.input = input;
  input.addEventListener('change', change);
  return label;
}
export function status() {
  const line = h('div', { class: 'status', role: 'status' });
  line.show = (text, bad = false) => { line.textContent = text; line.classList.toggle('bad', bad); };
  return line;
}
