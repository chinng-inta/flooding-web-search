// 画面の全体。文字列はすべてtextContentで入れ、HTMLとして解釈させない。
import { api, changes, login, hasSession, ApiError } from './api.js';
import { languages, loadLanguage, t, known, language, number, when } from './i18n.js';
import { h, button, field, check, status, fill } from './dom.js';

const root = document.getElementById('app');
// refreshは、3秒ごとにui.stateを読み直した後に呼ぶ。今の内容で決まる案内は、ここで追従させる。
const ui = { tab: 'links', state: null, refresh: [] };
let poll = 0, polling = false;

function failed(line, error) {
  if (error instanceof ApiError && error.code === 'session_expired') { closed('session_expired'); return; }
  if (error.text) { line.show(error.text, true); return; }
  const code = error instanceof ApiError ? error.code : 'offline';
  const detail = error instanceof ApiError && error.detail && language() === 'ja' ? ` ${error.detail}` : '';
  line.show(t(`error.${code}`) + detail, true);
}

// busyは、処理の間だけボタンを止め、結果か失敗を同じ場所に出す。
async function busy(control, line, work) {
  control.disabled = true;
  line.show(t('common.working'));
  try { line.show((await work()) || ''); } catch (error) { failed(line, error); } finally { control.disabled = false; }
}

function closed(code) {
  clearInterval(poll);
  fill(root, h('main', {}, h('section', {},
    h('h1', {}, t('closed.title')),
    h('p', {}, t(`error.${code}`)),
    h('p', {}, t('closed.how')),
    h('pre', {}, 'fws ui'),
    h('p', { class: 'quiet' }, t('closed.docker')),
    h('pre', {}, 'docker compose exec fws fws ui -config /etc/fws/config.yaml'))));
}

// ---- 接続 ----
// 設定ファイルには、ブラウザーが読めない書き方の接続先もありうる。画面ごと止めず、書かれたまま見せる。
function peerName(p) {
  if (p.official) return t(`relay.${p.official}`);
  try { return new URL(p.url).hostname || p.url; } catch { return p.url; }
}

function peerState(p, chosen) {
  const line = (kind, ...text) => h('span', {}, h('span', { class: `dot ${kind}` }), ...text);
  if (chosen !== p.selected) return line('waiting', t(chosen ? 'links.willConnect' : 'links.willCut'));
  if (!p.selected) return line('', t('links.off'));
  if (p.state === 'connected') return line('connected', t(p.updating ? 'links.updating' : 'links.connected'));
  if (!p.reason) return line('waiting', t('links.connecting'));
  const why = t(`reason.${p.reason}`, { version: p.remote_version || '?' });
  const extra = p.reason === 'refused' && known(`refusal.${p.detail}`) ? ` ${t(`refusal.${p.detail}`)}` : '';
  const retry = p.retry_at ? h('span', { class: 'hint' }, t('links.retry', { time: when(p.retry_at, { timeStyle: 'medium' }) })) : null;
  return line('failed', why, extra, retry);
}

function linksPage() {
  const line = status();
  const chosen = new Map(ui.state.peers.map((p) => [p.url, p.selected]));
  const locked = ui.state.public;
  const list = h('ul', { class: 'list' });
  const notes = h('div', { 'aria-live': 'polite' });
  const save = button(t('links.save'), 'main', () => busy(save, line, async () => {
    ui.state = await api('PUT', '/api/peers', { selected: [...chosen].filter(([, on]) => on).map(([url]) => url) });
    return t('links.saved');
  }).then(draw));
  const rows = new Map();
  function draw() {
    const peers = ui.state.peers;
    for (const url of [...chosen.keys()]) if (!peers.some((p) => p.url === url)) chosen.delete(url);
    for (const p of peers) if (!chosen.has(p.url)) chosen.set(p.url, p.selected);
    const signature = peers.map((p) => p.url + p.key + p.source).join('\n');
    if (list.dataset.signature !== signature) {
      list.dataset.signature = signature;
      rows.clear();
      fill(list, ...peers.map((p) => {
        const box = h('input', { type: 'checkbox', disabled: locked });
        box.addEventListener('change', () => { chosen.set(p.url, box.checked); draw(); });
        const state = h('div', { class: 'state' });
        rows.set(p.url, { box, state });
        return h('li', {}, h('div', { class: 'peer' },
          h('label', { class: 'check' }, box, h('span', {},
            h('strong', {}, peerName(p)),
            h('span', { class: 'tag' }, t(`source.${p.source}`)),
            p.auth_mode === 'trusted_proxy' ? h('span', { class: 'tag warn' }, t('links.proxied')) : null,
            h('span', { class: 'hint addr' }, p.url),
            p.official ? h('span', { class: 'hint' }, t(`relay.${p.official}.note`)) : null,
            p.auth_mode === 'trusted_proxy' ? h('span', { class: 'hint' }, t('links.proxiedNote')) : null,
            p.key === 'mismatch' ? h('span', { class: 'notice' }, t('links.keyMismatch')) : null,
            p.key === 'missing' ? h('span', { class: 'hint' }, t('links.keyMissing')) : null)),
          state),
          p.source === 'added' && !locked ? remove(p) : null);
      }));
    }
    for (const p of peers) {
      const row = rows.get(p.url);
      row.box.checked = chosen.get(p.url);
      const next = peerState(p, chosen.get(p.url));
      if (row.state.textContent !== next.textContent) fill(row.state, next);
    }
    const on = peers.filter((p) => chosen.get(p.url));
    const note = on.length === 0 ? 'links.none' : on.every((p) => p.role === 'reserve') ? 'links.onlyReserve' : '';
    if (notes.dataset.note !== note) {
      notes.dataset.note = note;
      fill(notes, note ? h('div', { class: 'notice' }, t(note)) : null);
    }
    save.disabled = locked || peers.every((p) => p.selected === chosen.get(p.url));
  }
  function remove(p) {
    const b = button(t('links.remove'), 'plain', () => busy(b, line, async () => { ui.state = await api('DELETE', '/api/peers', { url: p.url }); draw(); return t('links.removed'); }));
    return b;
  }
  ui.refresh.push(draw);
  draw();
  return [h('section', {},
    h('h1', {}, t('links.title')), h('p', { class: 'quiet' }, t('links.about')),
    locked ? h('div', { class: 'notice' }, t('common.public')) : null,
    list, notes,
    h('div', { class: 'row' }, save), line,
    h('p', { class: 'quiet' }, t('links.reach'))),
  locked ? null : addPeer(draw), locked ? null : resetPanel(() => { chosen.clear(); draw(); })];
}

function addPeer(draw) {
  const url = h('input', { type: 'url', placeholder: 'wss://relay.example.org:8443/ws', autocomplete: 'off', spellcheck: 'false' });
  const key = h('input', { placeholder: 'ed25519:…', autocomplete: 'off', spellcheck: 'false' });
  const mode = h('select', {}, h('option', { value: 'tls_exporter' }, t('add.direct')), h('option', { value: 'trusted_proxy' }, t('add.proxy')));
  const line = status();
  const body = () => ({ url: url.value.trim(), peer_id: key.value.trim(), auth_mode: mode.value });
  const test = button(t('add.test'), '', () => busy(test, line, async () => {
    const tested = body();
    const r = await api('POST', '/api/peers/probe', tested);
    // 待つ間に書き換えた接続先に、前の結果を見せない。
    if (JSON.stringify(tested) !== JSON.stringify(body())) return '';
    if (!r.ok) throw Object.assign(new Error('probe'), { text: t(`reason.${r.reason}`, { version: r.remote_version || '?' }) });
    return t(tested.auth_mode === 'trusted_proxy' ? 'add.okProxy' : 'add.ok');
  }));
  const add = button(t('add.save'), 'main', () => busy(add, line, async () => {
    const added = body();
    ui.state = await api('POST', '/api/peers', added);
    if (JSON.stringify(added) === JSON.stringify(body())) url.value = key.value = '';
    draw();
    return t('add.saved');
  }));
  for (const input of [url, key, mode]) input.addEventListener('input', () => { if (!test.disabled && !add.disabled) line.show(''); });
  return h('section', {}, h('h2', {}, t('add.title')), h('p', { class: 'quiet' }, t('add.about')),
    field(t('add.url'), url), field(t('add.key'), key, t('add.keyHint')), field(t('add.mode'), mode),
    h('div', { class: 'row' }, test, add), line);
}

function resetPanel(draw) {
  const line = status(), ask = h('div', {});
  const send = (confirm) => async (seen) => {
    try {
      ui.state = await api('POST', '/api/settings/reset', { confirm, ...seen });
    } catch (e) {
      if (!(e instanceof ApiError) || e.code !== 'confirm_serve') throw e;
      // 設定ファイルでは提供する。止めている今の状態から戻す前に、もう一度確かめる。
      if (confirm) ui.state = await api('GET', '/api/state'); // 見せた後に、自動で入れる設定に変わっていた
      askServe(ask, line, send(true), () => b.focus());
      return '';
    }
    fill(ask);
    draw();
    return t('reset.done');
  };
  const b = button(t('reset.button'), '', () => busy(b, line, send(false)));
  return h('section', {}, h('h2', {}, t('reset.title')), h('p', { class: 'quiet' }, t('reset.about')), h('div', { class: 'row' }, b), ask, line);
}

// ---- 検索 ----
// 選べる言語。名前はブラウザーが持つ一覧から、表示言語で出す。
function searchLanguages() {
  const names = new Intl.DisplayNames([language(), 'en'], { type: 'language' });
  const mine = language().split('-')[0];
  return 'ar bn cs da de el en es fa fi fr he hi hu id it ja ko ms nb nl pl pt ro ru sv ta th tr uk ur vi zh'.split(' ')
    .map((id) => [id, names.of(id)]).sort((a, b) => (b[0] === mine) - (a[0] === mine) || a[1].localeCompare(b[1], language()));
}

function searchPage() {
  const query = h('input', { type: 'search', autocomplete: 'off', maxlength: '1000' });
  const lang = h('select', {}, h('option', { value: '' }, t('search.anyLanguage')), ...searchLanguages().map(([id, name]) => h('option', { value: id }, name)));
  const category = h('select', {}, h('option', { value: '' }, t('search.anyCategory')));
  api('GET', '/api/categories').then((paths) => category.append(...paths.map((p) => h('option', { value: p }, p))), () => {});
  const line = status(), results = h('div', { 'aria-live': 'polite' });
  const go = button(t('search.title'), 'main', () => {});
  // 送る先は、画面に出している案内のとおりにする。つながったことに画面が気付く前なら、自分の索引だけを調べる。
  const where = h('p', { class: 'quiet', role: 'status' });
  let local;
  function tell() {
    if (local === !ui.state.connections) return;
    local = !ui.state.connections;
    where.textContent = t(local ? 'search.localOnly' : 'search.goesTo');
  }
  go.type = 'submit';
  const form = h('form', {}, field(t('search.query'), query, t('search.hint')),
    h('div', { class: 'pair' }, field(t('search.lang'), lang), field(t('search.category'), category)),
    h('div', { class: 'row' }, go), where);
  ui.refresh.push(tell);
  tell();
  form.addEventListener('submit', (event) => {
    event.preventDefault();
    const text = query.value.trim();
    if (!text || go.disabled) return;
    fill(results);
    busy(go, line, async () => {
      try {
        show(await api('POST', '/api/search', { query: text, lang: lang.value, category: category.value, local }));
      } catch (e) {
        if (!(e instanceof ApiError) || e.code !== 'query_blocked' || !e.body.kinds) throw e;
        fill(results, blockedNote(e.body.kinds));
      }
      return '';
    });
  });
  function show(out) {
    fill(results, h('section', {}, h('h2', {}, t('search.count', { n: number(out.hits.length) })),
      out.sent_query ? h('div', { class: 'sent' }, h('span', { class: 'quiet' }, t('search.sent')), h('strong', {}, out.sent_query)) : null,
      out.partial ? h('p', { class: 'quiet' }, t('search.partial')) : null,
      out.hits.length === 0 ? h('p', {}, t('search.zero')) : null,
      h('ul', { class: 'list' }, ...out.hits.map(hit))));
  }
  return [h('section', {}, h('h1', {}, t('search.title')), form, line), results];
}

const blockedNote = (kinds) => h('div', { class: 'notice' }, h('p', {}, t('search.blocked')),
  h('ul', {}, ...kinds.map((k) => h('li', {}, t(`kind.${k}`)))), h('p', {}, t('search.blockedHow')));

// safeURLは、http・https以外の行き先を開かせない。
function safeURL(raw) {
  try { const u = new URL(raw); return u.protocol === 'http:' || u.protocol === 'https:' ? u : null; } catch { return null; }
}
const link = (raw, text) => {
  const u = safeURL(raw);
  return u ? h('a', { href: u.href, target: '_blank', rel: 'noopener noreferrer nofollow' }, text) : h('strong', {}, text);
};
function hit(x) {
  const u = safeURL(x.url);
  const trusted = (x.sources || []).some((s) => s.trusted);
  return h('li', { class: 'hit' }, link(x.url, x.title || x.url), h('div', { class: 'addr' }, u ? u.host + u.pathname : x.url),
    x.description ? h('p', {}, x.description.length > 300 ? `${x.description.slice(0, 300)}…` : x.description) : null,
    h('div', { class: 'quiet' }, t(x.peer_id === ui.state.peer_id ? 'search.fromMine' : trusted ? 'search.fromTrusted' : 'search.fromPeer', { peer: x.peer_id.slice(8, 20) })));
}

// ---- 設定 ----
function prefsPage() {
  const locked = ui.state.public;
  return [locked ? h('div', { class: 'notice' }, t('common.public')) : null, languagePanel(), guardPanel(), servePanel(locked), crawlerPanel(locked), aboutPanel()];
}

function languagePanel() {
  const line = status();
  const pick = h('select', {}, ...Object.entries(languages).map(([id, name]) => h('option', { value: id, lang: id, selected: id === language() }, name)));
  pick.addEventListener('change', () => busy(pick, line, async () => {
    ui.state = await api('PUT', '/api/language', { language: pick.value });
    await loadLanguage(ui.state.language);
    render();
    return '';
  }).then(() => { pick.value = language(); })); // 変えられなければ、今の言語の表示に戻す
  return h('section', {}, h('h2', {}, t('language.title')), field(t('language.label'), pick, t('language.hint')), line);
}

function guardPanel() {
  const box = h('section', {}, h('h2', {}, t('guard.title')), h('p', { class: 'quiet' }, t('guard.about')));
  const line = status(), body = h('div', {});
  box.append(body, line);
  let now, sync = () => {};
  // 失敗したら、実際の設定を読み直す。返事だけが届かず、保存はできていることもある。
  const save = async (edit) => {
    const { revision } = now;
    try { return await put(edit); } catch (e) {
      try { now = await api('GET', '/api/guard'); } catch { /* 読めなければ、最後に読めた内容のまま */ }
      if (now.revision !== revision) draw();
      throw e;
    }
  };
  // editは、今の内容に加える変更。開いている間にほかで変わっていたら、新しい内容にもう一度加える。
  const put = async (edit) => {
    for (let left = 5; ; left--) {
      const { words, allow, stop, revision } = now, change = edit(now);
      try {
        now = await api('PUT', '/api/guard', { words, allow, stop, ...change, revision });
        draw();
        return t('common.saved');
      } catch (e) {
        if (!(e instanceof ApiError) || e.code !== 'settings_changed' || !left) throw e;
        now = await api('GET', '/api/guard');
      }
    }
  };
  function draw() {
    const word = h('input', { autocomplete: 'off', maxlength: '80' }), to = h('input', { autocomplete: 'off', maxlength: '80' });
    const action = h('select', {}, h('option', { value: 'replace' }, t('guard.replace')), h('option', { value: 'block' }, t('guard.block')));
    const toField = field(t('guard.to'), to, t('guard.toHint'));
    action.addEventListener('change', () => { toField.hidden = action.value !== 'replace'; });
    const add = button(t('guard.add'), 'main', () => {
      const entry = { word: word.value, action: action.value, replace: action.value === 'replace' ? to.value : '' };
      busy(add, line, () => save((v) => ({ words: [...v.words, entry] })));
    });
    const found = h('select', {}, h('option', { value: '' }, t('guard.strip')), h('option', { value: 'stop' }, t('guard.block')));
    found.addEventListener('change', () => { const stop = found.value === 'stop'; busy(found, line, () => save(() => ({ stop }))).then(() => sync()); });
    const kinds = now.kinds.map((k) => {
      const box = check(t(`kind.${k}`), false, () => {
        const on = box.input.checked;
        busy(box.input, line, () => save((v) => ({ allow: v.kinds.filter((x) => (x === k ? !on : v.allow.includes(x))) }))).then(() => sync());
      });
      return [k, box];
    });
    // 保存できなかったときに、選んだだけの内容を見せ続けない。表示は、いつも今の内容に合わせる。
    sync = () => {
      found.value = now.stop ? 'stop' : '';
      for (const [k, box] of kinds) box.input.checked = !now.allow.includes(k);
    };
    sync();
    fill(body,
      now.words.length ? h('ul', { class: 'list' }, ...now.words.map((w) => {
        const drop = button(t('guard.remove'), 'plain', () => busy(drop, line, () => save((v) => {
          // 見せた後に「止める」などへ変わっていれば、消さずに今の内容を見せる。
          const same = v.words.find((x) => x.word === w.word);
          if (same && (same.action !== w.action || (same.replace || '') !== (w.replace || ''))) throw new ApiError('settings_changed');
          return { words: v.words.filter((x) => x.word !== w.word) };
        })));
        drop.setAttribute('aria-label', `${t('guard.remove')}: ${w.word}`);
        const what = w.action === 'block' ? t('guard.isBlocked') : w.replace ? t('guard.isReplaced', { to: w.replace }) : t('guard.isRemoved');
        return h('li', { class: 'peer' }, h('label', {}, h('strong', { class: 'addr' }, w.word), h('span', { class: 'hint addr' }, what)), drop);
      })) : h('p', {}, t('guard.empty')),
      h('div', { class: 'pair' }, field(t('guard.word'), word), field(t('guard.action'), action)), toField, h('div', { class: 'row' }, add),
      h('h3', {}, t('guard.kinds')), h('p', { class: 'quiet' }, t('guard.kindsAbout')), field(t('guard.action'), found),
      ...kinds.map(([, box]) => box),
      h('p', { class: 'quiet' }, t('guard.stored')));
  }
  api('GET', '/api/guard').then((v) => { now = v; draw(); }, (e) => failed(line, e));
  return box;
}

// askServeは、索引の提供を始める前に、何が公開されるかを見せて確かめる。startには、見せた内容を渡す。
function askServe(ask, line, start, cancelled) {
  const seen = { auto_ingest: !!ui.state.auto_ingest };
  const yes = button(t('serve.yes'), 'main', () => busy(yes, line, () => start(seen))), no = button(t('common.cancel'), '', () => { fill(ask); cancelled(); });
  fill(ask, h('div', { class: 'notice' }, h('p', {}, t('serve.ask', { n: number(ui.state.documents || 0) })), ui.state.auto_ingest ? h('p', {}, t('serve.askAuto')) : null, h('div', { class: 'row' }, yes, no)));
  yes.focus();
}

function servePanel(locked) {
  const line = status(), ask = h('div', {});
  const send = (serve) => async (seen) => {
    try {
      ui.state = await api('PUT', '/api/serve', { serve, confirm: serve, ...seen });
    } catch (e) {
      if (!(e instanceof ApiError) || e.code !== 'confirm_serve') throw e;
      // 見せた後に、集めたページを自動で入れる設定に変わっていた。今の内容を見せて、もう一度確かめる。
      ui.state = await api('GET', '/api/state');
      askServe(ask, line, send(true), () => box.input.focus());
      return '';
    }
    draw();
    return t(serve ? 'serve.started' : 'serve.stopped');
  };
  const box = check(t('serve.label'), false, () => {
    if (!box.input.checked) { fill(ask); busy(box.input, line, send(false)).then(draw); return; }
    box.input.checked = false;
    askServe(ask, line, send(true), () => box.input.focus());
  });
  box.input.disabled = locked;
  const now = h('p', { class: 'quiet' });
  let shown;
  function draw() { shown = ui.state.serve; box.input.checked = shown; now.textContent = t(ui.state.serve ? 'serve.on' : 'serve.off'); fill(ask); }
  draw();
  ui.refresh.push(() => { if (ui.state.serve !== shown && !box.input.disabled) draw(); });
  return h('section', {}, h('h2', {}, t('serve.title')), box, now, ask, line);
}

function aboutPanel() {
  const s = ui.state;
  return h('section', {}, h('h2', {}, t('about.title')), h('dl', {},
    h('dt', {}, t('about.key')), h('dd', {}, s.peer_id), h('dt', {}, t('about.documents')), h('dd', {}, number(s.documents || 0)),
    h('dt', {}, t('about.version')), h('dd', {}, s.version), h('dt', {}, t('about.source')), h('dd', {}, link(s.source, s.source))));
}

// ---- クローラー ----
function crawlerPanel(locked) {
  const box = h('section', {}, h('h2', {}, t('crawl.title')), h('p', { class: 'quiet' }, t('crawl.about')));
  const report = h('div', { 'aria-live': 'polite' }), form = h('div', {}), line = status(), pending = h('div', {});
  box.append(report, pending, form);
  let now, showing = false, tellPending = () => {}, showKey = () => {};
  const act = (b, path, done) => busy(b, line, async () => { now = { ...await api('POST', path), settings: now.settings, revision: now.revision }; return t(done); }).then(drawReport);

  function drawReport() {
    const parts = [], last = now.last;
    if (now.running) {
      parts.push(h('p', {}, h('span', { class: 'dot waiting' }), t('crawl.running', { time: when(now.running.started_at) })));
      const stop = button(t('crawl.stop'), '', () => act(stop, '/api/crawler/stop', 'crawl.stopping'));
      parts.push(h('div', { class: 'row' }, stop));
    } else if (last) {
      parts.push(h('p', {}, t(`crawl.result.${last.result}`, { time: when(last.finished_at) })), h('dl', {},
        h('dt', {}, t('crawl.fetched')), h('dd', {}, number(last.fetched)), h('dt', {}, t('crawl.records')), h('dd', {}, number(last.records)),
        ...(last.ingested ? [h('dt', {}, t('crawl.ingested')), h('dd', {}, number(last.ingested))] : []), h('dt', {}, t('crawl.excluded')), h('dd', {}, number(last.excluded)),
        h('dt', {}, t('crawl.failedSites')), h('dd', {}, number(last.failed))));
      const skipped = Object.entries(last.skipped || {});
      if (skipped.length) parts.push(h('details', {}, h('summary', {}, t('crawl.skipped')), h('ul', {}, ...skipped.map(([k, n]) => h('li', {}, `${k.startsWith('http_') ? t('skip.http', { code: k.slice(5) }) : t(`skip.${k}`)}: ${number(n)}`)))));
      if (last.error) parts.push(h('details', {}, h('summary', {}, t('crawl.detail')), h('p', { class: 'addr' }, last.error)));
    }
    if (now.next) parts.push(h('p', { class: 'quiet' }, t('crawl.next', { time: when(now.next) })));
    if (now.pending && !showing) {
      const open = button(t('crawl.review', { n: number(now.pending) }), 'main', () => busy(open, line, async () => { showing = true; await drawPending(); drawReport(); return ''; }));
      parts.push(h('div', { class: 'row' }, open));
    }
    fill(report, ...parts);
    if (run) run.disabled = locked || !!now.running || !now.settings.mode;
  }

  async function drawPending() {
    const r = await api('GET', '/api/crawler/pending');
    now.pending = r.total;
    if (!showing) return; // 待つ間に閉じた
    if (!r.total) { showing = false; fill(pending); return; }
    const boxes = r.items.map((x) => h('input', { type: 'checkbox', checked: true, 'aria-label': x.title }));
    const keys = (on) => r.items.filter((_, i) => boxes[i].checked === on).map((x) => x.key);
    // 誰に見えるようになるかを見せた文。提供を始めたり止めたりしたら、一緒に変える。
    const about = h('p', { class: 'quiet', role: 'status' });
    let open;
    tellPending = () => {
      if (open === ui.state.serve) return;
      open = ui.state.serve;
      about.textContent = t(open ? 'pending.public' : 'pending.private');
    };
    tellPending();
    const decide = (b, approve, discard) => busy(b, line, async () => {
      let out;
      try {
        out = await api('POST', '/api/crawler/pending', { approve, discard, public: open });
      } catch (e) {
        // 見ている間に内容が変わった。今の一覧を見せて、もう一度選んでもらう。
        if (e instanceof ApiError && (e.code === 'crawl_changed' || e.code === 'crawl_public')) {
          ui.state = await api('GET', '/api/state');
          await drawPending(); drawReport();
        }
        throw e;
      }
      await drawPending(); drawReport();
      return t('pending.done', { n: number(out.added), x: number(out.excluded) });
    });
    const yes = button(t('pending.approve'), 'main', () => decide(yes, keys(true), keys(false)));
    const no = button(t('pending.discard'), '', () => decide(no, [], r.items.map((x) => x.key)));
    const hide = button(t('common.close'), 'plain', () => { showing = false; fill(pending); drawReport(); });
    fill(pending, h('h3', {}, t('pending.title', { n: number(r.items.length), total: number(r.total) })),
      about,
      h('ul', { class: 'list' }, ...r.items.map((x, i) => h('li', { class: 'peer hit' }, boxes[i], h('div', {}, link(x.url, x.title), h('div', { class: 'addr' }, x.url),
        x.description ? h('div', {}, x.description) : null,
        x.categories ? h('div', { class: 'quiet' }, x.categories.join(', ')) : null)))),
      h('div', { class: 'row' }, yes, no, hide));
  }

  let run;
  function drawForm() {
    const s = now.settings;
    const option = (v, text, now) => h('option', { value: v, selected: v === now }, text);
    const mode = h('select', {}, option('sites', t('crawl.sites'), s.mode), option('web', t('crawl.web'), s.mode));
    const seeds = h('textarea', { placeholder: 'https://www.example.com/', spellcheck: 'false' }, (s.seeds || []).join('\n'));
    const wikipedia = h('input', { value: (s.wikipedia || []).join(', '), placeholder: 'ja, en' });
    const exclude = h('textarea', { placeholder: 'example.org', spellcheck: 'false' }, (s.exclude || []).join('\n'));
    const limit = h('input', { type: 'number', min: '1', max: String(now.max_pages), value: String(s.limit || 50) });
    const agent = h('input', { value: s.agent || '', placeholder: 'my-crawler/1.0 (+https://www.example.net/bot)', spellcheck: 'false' });
    const provider = h('select', {}, option('none', t('classify.none'), s.provider || 'none'), ...now.providers.map((p) => option(p.id, { jev: 'Jev (TypeSafe AI)', openai: 'OpenAI', gemini: 'Gemini' }[p.id], s.provider)));
    const model = h('input', { value: s.model || '', autocomplete: 'off', maxlength: '100' });
    const threshold = h('input', { type: 'number', min: '0.05', max: '1', step: '0.05', value: String(s.threshold || 0.5) });
    const handling = h('select', {}, option('check', t('crawl.byHand'), s.auto_ingest ? 'auto' : 'check'), option('auto', t('crawl.auto'), s.auto_ingest ? 'auto' : 'check'));
    const daily = check(t('crawl.daily'), !!s.scheduled, () => {});
    const at = h('input', { type: 'time', value: s.daily_at || '04:00' });
    // 時刻は、このPCの時間帯かUTCで決める。前に別の時間帯で保存していれば、それも残す。
    const here = Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC';
    const zones = [...new Set([here, 'UTC', s.time_zone || here])];
    const zone = h('select', {}, ...zones.map((z) => option(z, z === here ? t('crawl.zoneSystem', { zone: z }) : z, s.time_zone || here)));
    const classify = h('div', {}), web = h('div', {}), ask = h('div', {});

    let filled = false;
    function toggle() {
      web.hidden = mode.value !== 'web';
      const none = provider.options[0];
      none.disabled = mode.value === 'web';
      // 広げる集め方では分類が要る。画面が選んだだけなら、戻したときに元へ戻す。
      if (none.disabled && provider.value === 'none') { provider.value = 'jev'; filled = true; }
      else if (!none.disabled && filled) { provider.value = 'none'; filled = false; }
      const p = now.providers.find((x) => x.id === provider.value);
      classify.hidden = !p;
      if (p) {
        model.placeholder = t('classify.default', { model: p.model });
        if (keyBox.dataset.provider !== p.id) { keyBox.dataset.provider = p.id; keyLine = status(); fill(keyPlace, keyLine); }
        drawKey(p);
      }
    }
    // 保存やテストを待つ間に、分類サービスの選択が変わることがある。遅れた結果で、今の選択の表示を変えない。
    // 結果の行はサービスごとに作り、前のサービスの結果は、外した行に出る。
    const keyBox = h('div', {}), keyPlace = h('div', {});
    let keyLine = status();
    fill(keyPlace, keyLine);
    showKey = (id) => { if (provider.value === id) drawKey(now.providers.find((x) => x.id === id)); };
    function drawKey(p) {
      const update = (b, method, body, done) => busy(b, keyLine, async () => { now.providers = (await api(method, `/api/keys/${p.id}`, body)).providers; showKey(p.id); return t(done); });
      const input = h('input', { type: 'password', autocomplete: 'off', spellcheck: 'false' });
      const keep = button(t('key.save'), '', () => update(keep, 'PUT', { key: input.value }, 'key.saved'));
      const test = button(t('key.test'), '', () => busy(test, keyLine, async () => t('key.ok', { model: (await api('POST', `/api/keys/${p.id}/test`, { model: model.value.trim() })).model })));
      const drop = button(t('key.delete'), '', () => update(drop, 'DELETE', undefined, 'key.deleted'));
      for (const b of [keep, test, drop]) b.disabled = locked;
      fill(keyBox, h('p', {}, t(`key.${p.key}`)), field(t(p.key === 'file' ? 'key.replace' : 'key.label'), input, t('key.hint')),
        h('div', { class: 'row' }, keep, p.key !== 'none' ? test : null, p.key === 'file' ? drop : null),
        p.key === 'file' && p.has_env ? h('p', { class: 'quiet' }, t('key.fallsBack')) : null,
        p.key !== 'none' ? h('p', { class: 'quiet' }, t('key.testNote')) : null);
    }
    provider.addEventListener('change', () => { filled = false; toggle(); });
    mode.addEventListener('change', toggle);
    fill(web, field(t('crawl.wikipedia'), wikipedia, t('crawl.wikipediaHint')), field(t('crawl.exclude'), exclude, t('crawl.excludeHint')));
    fill(classify, h('p', { class: 'quiet' }, t('classify.about')), keyBox, keyPlace, h('div', { class: 'pair' }, field(t('classify.model'), model), field(t('classify.threshold'), threshold)));

    const words = (text, between) => text.split(between).filter(Boolean);
    const lines = /\s+/, list = /[\s,]+/; // カンマはURLの一部になる
    // 今の集め方では隠れている項目も、そのまま残す。除外したドメインが消えると、前に見つけて待っているページを集めてしまう。
    const collect = () => ({
      mode: mode.value, seeds: words(seeds.value, lines), wikipedia: words(wikipedia.value, list), exclude: words(exclude.value, list),
      limit: Math.trunc(Number(limit.value)) || 0, agent: agent.value.trim(), provider: provider.value, model: model.value.trim(), threshold: Number(threshold.value) || 0,
      auto_ingest: handling.value === 'auto', scheduled: daily.input.checked, daily_at: at.value, time_zone: zone.value,
    });
    const store = (confirm) => async () => {
      try {
        now = await api('PUT', '/api/crawler', { settings: collect(), revision: now.revision, confirm });
      } catch (e) {
        // 開いている間に、ほかの画面で変わっていた。新しい設定を見せて、もう一度変えてもらう。
        if (e instanceof ApiError && e.code === 'settings_changed') { now = await api('GET', '/api/crawler'); drawForm(); }
        if (!(e instanceof ApiError) || e.code !== 'confirm_auto') throw e;
        const yes = button(t('crawl.autoYes'), 'main', () => busy(yes, line, store(true))), no = button(t('common.cancel'), '', () => fill(ask));
        fill(ask, h('div', { class: 'notice' }, h('p', {}, t('crawl.autoAsk')), h('div', { class: 'row' }, yes, no)));
        yes.focus();
        return '';
      }
      fill(ask);
      ui.state = await api('GET', '/api/state');
      drawReport();
      return t('common.saved');
    };
    const save = button(t('common.save'), 'main', () => busy(save, line, store(false)));
    save.disabled = locked;
    run = button(t('crawl.run'), '', () => act(run, '/api/crawler/run', 'crawl.started'));
    const file = h('textarea', { spellcheck: 'false' });
    const load = button(t('import.button'), '', () => busy(load, line, async () => {
      const { settings, limit_lowered } = await api('POST', '/api/crawler/import', { yaml: file.value });
      // 省かれた項目に前の値を残さない。残すと、書かれていない分類サービスへ送り続けることになる。
      // サイトを決めて集める設定には、除外とWikipediaの項目がないので、画面では隠れたまま残す。
      const { auto_ingest, scheduled, daily_at, time_zone, exclude, wikipedia } = now.settings;
      const hidden = settings.mode === 'sites' ? { exclude, wikipedia } : {};
      now.settings = { ...settings, ...hidden, auto_ingest, scheduled, daily_at, time_zone };
      drawForm();
      return limit_lowered ? t('import.lowered', { n: number(settings.limit), max: number(now.max_pages) }) : t('import.done');
    }));
    fill(form, h('h3', {}, t('crawl.settings')),
      field(t('crawl.mode'), mode, t('crawl.modeHint')), field(t('crawl.seeds'), seeds, t('crawl.seedsHint')), web,
      h('div', { class: 'pair' }, field(t('crawl.limit'), limit), field(t('crawl.handling'), handling)),
      field(t('crawl.agent'), agent, t('crawl.agentHint')),
      field(t('classify.title'), provider), classify,
      daily, h('div', { class: 'pair' }, field(t('crawl.at'), at), field(t('crawl.zone'), zone)), ask,
      h('div', { class: 'row' }, save, run), h('p', { class: 'quiet' }, t('crawl.runHint')), line,
      locked ? null : h('details', {}, h('summary', {}, t('import.title')), field(t('import.label'), file, t('import.hint')), h('div', { class: 'row' }, load)));
    toggle();
    drawReport();
  }
  api('GET', '/api/crawler').then((v) => { now = v; drawForm(); }, (e) => { box.append(line); failed(line, e); });
  ui.refresh.push(async () => {
    tellPending();
    if (!now) return;
    const was = now.running, before = changes();
    const fresh = await api('GET', '/api/crawler', undefined, true);
    if (before !== changes()) return; // 待つ間に操作があれば、古い内容かもしれない
    now = { ...fresh, settings: now.settings, revision: now.revision, providers: now.providers };
    if (!showing || was && !now.running) drawReport();
  });
  return box;
}

// ---- 全体 ----
const pages = { search: searchPage, links: linksPage, prefs: prefsPage };

function render() {
  document.documentElement.lang = language();
  ui.refresh = [];
  const panel = h('main', { role: 'tabpanel', id: 'panel', 'aria-labelledby': `tab-${ui.tab}` });
  const tabs = Object.keys(pages).map((id) => h('button', { type: 'button', role: 'tab', id: `tab-${id}`, 'aria-selected': String(id === ui.tab), 'aria-controls': 'panel', tabindex: id === ui.tab ? '0' : '-1' }, t(`tab.${id}`)));
  tabs.forEach((b, i) => {
    b.addEventListener('click', () => go(Object.keys(pages)[i]));
    b.addEventListener('keydown', (e) => {
      const step = { ArrowRight: 1, ArrowLeft: -1 }[e.key];
      if (step) { go(Object.keys(pages)[(i + step + tabs.length) % tabs.length]); document.getElementById(`tab-${ui.tab}`).focus(); }
    });
  });
  fill(root, h('header', {}, h('div', { class: 'bar' }, h('span', { class: 'brand' }, 'flooding-web-search'), h('div', { role: 'tablist', 'aria-label': t('tab.label') }, ...tabs))), panel);
  fill(panel, ...pages[ui.tab]());
}
function go(tab) { ui.tab = tab; render(); }

async function start() {
  await loadLanguage('en');
  const code = location.hash.slice(1);
  if (code) history.replaceState(null, '', location.pathname);
  try {
    if (code) await login(code);
    if (!hasSession()) { closed('session_expired'); return; }
    ui.state = await api('GET', '/api/state');
    await loadLanguage(ui.state.language);
  } catch (e) {
    closed(e instanceof ApiError ? e.code : 'offline');
    return;
  }
  render();
  poll = setInterval(async () => {
    if (document.hidden || polling) return;
    polling = true;
    try {
      const before = changes(), fresh = await api('GET', '/api/state', undefined, true);
      // 待つ間に操作があれば、古い内容かもしれないので使わない。
      if (before === changes()) { ui.state = fresh; for (const refresh of [...ui.refresh]) await refresh(); }
    } catch (e) { if (e instanceof ApiError && e.code === 'session_expired') closed(e.code); } finally { polling = false; }
  }, 3000);
}
start();
