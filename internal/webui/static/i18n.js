// 表示言語。英語を必ず読み、ほかの言語にない文は英語で出す。
export const languages = { en: 'English', ja: '日本語', 'zh-Hans': '简体中文', ko: '한국어', es: 'Español', fr: 'Français', de: 'Deutsch', 'pt-BR': 'Português (Brasil)' };
let current = 'en', words = {}, english = {};

export async function loadLanguage(id) {
  if (!(id in languages)) id = 'en';
  const res = await fetch(`i18n/${id}.json`, { cache: 'no-store' });
  const loaded = res.ok ? await res.json() : {};
  if (id === 'en') english = loaded;
  words = loaded;
  current = id;
}
export const language = () => current;
export const known = (key) => key in english;
export function t(key, values = {}) {
  const text = words[key] ?? english[key] ?? key;
  return text.replace(/\{(\w+)\}/g, (all, name) => (name in values ? String(values[name]) : all));
}
export const number = (n) => new Intl.NumberFormat(current).format(n);
export const when = (at, style = { dateStyle: 'medium', timeStyle: 'short' }) => new Intl.DateTimeFormat(current, style).format(new Date(at));
