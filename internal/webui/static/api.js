// 画面の鍵は、このタブの中だけに置く。Cookieは、同じPCのほかのポートにも送られるため使わない。
const slot = 'fws-session';

export class ApiError extends Error {
  constructor(code, detail, body) { super(code); this.code = code; this.detail = detail; this.body = body; }
}
export const hasSession = () => !!sessionStorage.getItem(slot);

// changesは、何かを変える要求を始めた回数と終えた回数の和。読み直す間に、利用者の操作があったかを見分ける。
let count = 0;
export const changes = () => count;
export async function api(method, path, body, background) {
  if (method === 'GET') return request(method, path, body, background);
  count++;
  try { return await request(method, path, body, background); } finally { count++; }
}

// backgroundは、利用者の操作ではなく、画面が数秒ごとに行う更新。使っていない画面の期限を延ばさない。
async function request(method, path, body, background = false) {
  const headers = { Authorization: `Bearer ${sessionStorage.getItem(slot) || ''}` };
  if (body !== undefined) headers['Content-Type'] = 'application/json';
  if (background) headers['X-FWS-Background'] = '1';
  const res = await fetch(path, { method, headers, body: body === undefined ? undefined : JSON.stringify(body), cache: 'no-store', credentials: 'omit', redirect: 'error' });
  const out = await res.json().catch(() => null);
  if (!res.ok) {
    if (res.status === 401) sessionStorage.removeItem(slot);
    throw new ApiError((out && out.code) || 'unknown', out && out.detail, out);
  }
  return out;
}
export async function login(code) {
  sessionStorage.removeItem(slot);
  sessionStorage.setItem(slot, (await api('POST', '/api/session', { code })).key);
}
