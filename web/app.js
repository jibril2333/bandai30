// Bandai collection tracker — single-page client. Vanilla JS, hash routes,
// collection list driven by /api/collections.
const $ = id => document.getElementById(id);
const SITE_NAME = 'Bandai 收藏';

// Status vocabulary differs by collection type:
//  - kit:      assemble-it-yourself model → tracks build progress
//  - finished: pre-built toy (Tamashii etc.) → no buildステップ, just sealed/opened
// "ordered" sits between 想要 and 未拆: paid for, not in hand yet. It is
// deliberately NOT counted as 已拥有 anywhere — you can't build what hasn't
// arrived — but it does count as "marked", so it shows up under 我的收藏.
const STATUS_SETS = {
  kit: [
    { key: 'all', label: '全部' }, { key: 'none', label: '未拥有' }, { key: 'wishlist', label: '想要' },
    { key: 'ordered', label: '未到货' },
    { key: 'sealed', label: '未拆' }, { key: 'wip', label: '在做' }, { key: 'done', label: '已完成' },
  ],
  finished: [
    { key: 'all', label: '全部' }, { key: 'none', label: '未拥有' }, { key: 'wishlist', label: '想要' },
    { key: 'ordered', label: '未到货' },
    { key: 'sealed', label: '未拆' }, { key: 'done', label: '已开封' },
  ],
};
const STATUS_LABELS = {
  kit:      { none: '未拥有', wishlist: '想要', ordered: '未到货', sealed: '未拆', wip: '在做', done: '已完成' },
  finished: { none: '未拥有', wishlist: '想要', ordered: '未到货', sealed: '未拆', wip: '在做', done: '已开封' },
};
// In hand. Ordered is excluded on purpose: 已拥有 counts what you can pick up
// off the shelf, and folding pre-orders in would inflate it.
const isOwned = s => s === 'sealed' || s === 'wip' || s === 'done';
// The filters of 我的收藏, which spans every line: a kit is 已完成 where a
// finished figure is 已开封, so that one carries both names.
const MINE_FILTERS = [
  { key: '', label: '全部', has: () => true },
  { key: 'wishlist', label: '想要', has: s => s === 'wishlist' },
  { key: 'ordered', label: '未到货', has: s => s === 'ordered' },
  { key: 'owned', label: '已拥有', has: isOwned },
  { key: 'sealed', label: '未拆', has: s => s === 'sealed' },
  { key: 'wip', label: '在做', has: s => s === 'wip' },
  { key: 'done', label: '已完成 / 已开封', has: s => s === 'done' },
];
const statusSet = type => STATUS_SETS[type] || STATUS_SETS.kit;
const statusLabel = (key, type) => (STATUS_LABELS[type] || STATUS_LABELS.kit)[key] || key;

const state = {
  user: '',             // '' = visitor: the catalogue, and nobody's marks
  admin: false,
  noAuth: false,        // login is off; everyone is the same administrator
  ready: false,         // the session above and the collections below are loaded
  route: null,          // the route on screen
  returnTo: '',         // where to go back to after signing in
  collections: [],      // [{code,slug,name,family,tagline,color,scraper,...}]
  stats: {},            // { code: {total,none,...} }
  items: [],
  col: null,            // active collection object
  cats: [],
  filter: { search: '', category: 'all', franchise: 'all', status: 'all', isNew: false },
  view: localStorage.getItem('view') === 'list' ? 'list' : 'grid',
  editingId: null,
};

const byCode = code => state.collections.find(c => c.code === code);
const bySlug = slug => state.collections.find(c => c.slug === slug);

// ---------- API ----------
// Answers this tab already has, by path. Moving between pages draws from them
// at once and checks with the server afterwards (see revalidate), so a tap does
// not wait for the network. A write drops the ones it can have changed.
const seen = new Map();
const pending = new Map();   // requests under way, so that nothing is asked for twice
let seenGen = 0;
function forget() { seen.clear(); pending.clear(); seenGen++; }

// After an edit of one item: the lists it is in, and the account's own, which it
// may have joined.
function forgetItem(id) {
  for (const [path, data] of seen)
    if (path === '/api/items?marked=1' || (Array.isArray(data) && data.some(m => m && m.id === id))) seen.delete(path);
  pending.clear();
  seenGen++;
}

async function load(path) {
  if (seen.has(path)) return seen.get(path);
  if (pending.has(path)) return pending.get(path);
  const gen = seenGen;
  const request = api.fetch(path).then(data => {
    if (gen === seenGen) seen.set(path, data);   // not if a write overtook it
    return data;
  }).finally(() => { if (pending.get(path) === request) pending.delete(path); });
  pending.set(path, request);
  return request;
}

// Fetch what the other pages draw from, so that the first visit to one does not
// wait either. A request now and then takes seconds to get through to the
// server; here nobody is waiting for it. All of it is about 130 KB compressed.
// The collection on screen is left out: it is refetched once it has been left.
let warmTimer = 0;
function warmSoon() {
  clearTimeout(warmTimer);
  warmTimer = setTimeout(warm, 300);
}
function warm() {
  if (!state.ready || (navigator.connection && navigator.connection.saveData)) return;
  const here = state.route && state.route.code;
  const pages = [{ name: 'landing' }, ...state.collections.filter(c => c.code !== here).map(c => ({ name: 'collection', code: c.code }))];
  for (const path of pages.flatMap(routePaths)) load(path).catch(() => {});   // the visit itself asks again
}

const api = {
  async fetch(path, opts = {}) {
    opts.headers = { ...(opts.headers || {}) };
    if (opts.body && !(opts.body instanceof FormData) && typeof opts.body !== 'string') {
      opts.headers['Content-Type'] = 'application/json';
      opts.body = JSON.stringify(opts.body);
    }
    const r = await fetch(path, { credentials: 'same-origin', ...opts });
    // The session ended while the page was open. (A wrong password is a 401 as
    // well, and is the login form's to report.)
    if (r.status === 401 && !path.startsWith('/api/auth/')) {
      state.user = '';
      forget();
      closeModal(); closeView(); renderAccountMenu(); renderNav(); renderLogin();
      throw Object.assign(new Error('请先登录'), { signedOut: true });
    }
    if (!r.ok) {
      let msg = `HTTP ${r.status}`;
      try { const j = await r.json(); if (j.error) msg = j.error; } catch {}
      throw new Error(msg);
    }
    if (opts.method && opts.method !== 'GET') {
      const item = path.match(/^\/api\/items\/([^/]+)(\/photos)?/);
      if (item && (opts.method === 'PUT' || item[2])) forgetItem(decodeURIComponent(item[1]));
      else forget();
      warmSoon();
      if (path.startsWith('/api/auth/')) state.ready = false;   // someone else now, or nobody
    }
    if (r.status === 204) return null;
    return r.json();
  },
  me: () => api.fetch('/api/auth/me'),
  login: (u, p) => api.fetch('/api/auth/login', { method: 'POST', body: { username: u, password: p } }),
  logout: () => api.fetch('/api/auth/logout', { method: 'POST' }),
  register: (body) => api.fetch('/api/auth/register', { method: 'POST', body }),
  changePassword: (current, next) => api.fetch('/api/account/password', { method: 'PUT', body: { current, next } }),
  passkeys: () => api.fetch('/api/account/passkeys'),
  delPasskey: (id) => api.fetch(`/api/account/passkeys/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  invites: () => api.fetch('/api/invites'),
  createInvite: () => api.fetch('/api/invites', { method: 'POST' }),
  delInvite: (code) => api.fetch(`/api/invites/${encodeURIComponent(code)}`, { method: 'DELETE' }),
  collections: () => api.fetch('/api/collections'),
  stats: () => api.fetch('/api/stats'),
  // Only what the account records: status, nameZh, notes, photoUrl. Fields left
  // out keep their value; the official ones cannot be changed from here.
  saveItem: (id, patch) => api.fetch(`/api/items/${encodeURIComponent(id)}`, { method: 'PUT', body: patch }),
  deleteItem: (id) => api.fetch(`/api/items/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  upload: (file) => { const fd = new FormData(); fd.append('file', file); return api.fetch('/api/upload', { method: 'POST', body: fd }); },
  // slug omitted = refresh every collection
  scrape: (slug, mode) => api.fetch('/api/scrape' + (slug ? `/${slug}` : '') +
    (mode === 'full' ? '?mode=full' : ''), { method: 'POST' }),
  scrapeStatus: () => api.fetch('/api/scrape/status'),
  item: (id) => api.fetch(`/api/items/${encodeURIComponent(id)}`),
  addUserPhoto: (id, url, caption) => api.fetch(`/api/items/${encodeURIComponent(id)}/photos`,
    { method: 'POST', body: { url, caption: caption || '' } }),
  delUserPhoto: (id, pid) => api.fetch(`/api/items/${encodeURIComponent(id)}/photos/${pid}`,
    { method: 'DELETE' }),
  settings: () => api.fetch('/api/settings'),
  saveSettings: (s) => api.fetch('/api/settings', { method: 'PUT', body: s }),
  testNtfy: () => api.fetch('/api/settings/ntfy-test', { method: 'POST' }),
  retagFranchises: () => api.fetch('/api/franchises/refresh', { method: 'POST' }),
  backups: () => api.fetch('/api/backups'),
  runBackup: () => api.fetch('/api/backups', { method: 'POST' }),
};

// ---------- routing ----------
function currentRoute() {
  const [path, query] = location.hash.replace(/^#\/?/, '').split('?');
  const h = path.toLowerCase();
  if (!h) return { name: 'landing' };
  if (h === 'settings' || h === 'login') return { name: h };
  if (h === 'mine' || h.startsWith('mine/')) {
    const key = h.slice(5);
    return { name: 'mine', filter: MINE_FILTERS.some(f => f.key === key) ? key : '' };
  }
  if (h === 'register') return { name: 'register', invite: new URLSearchParams(query).get('invite') || '' };
  const c = bySlug(h);
  return c ? { name: 'collection', code: c.code } : { name: 'landing' };
}
window.addEventListener('hashchange', () => navigate().catch(failed));

// Go to a route, rendering even when it is the current one.
function go(hash) {
  if ((location.hash || '#/') === hash) render();
  else location.hash = hash;
}

// ---------- drawing the page ----------
function failed(e) {
  if (e.signedOut) return;     // the login form is already up
  $('main').innerHTML = `<div class="landing"><div class="empty">读取失败: ${escapeHtml(e.message)}</div></div>`;
}

// Raised by every render and navigation. A draw that waited for data checks it
// before touching the page, so the last tap wins over a slower earlier one.
let drawSeq = 0;

const loadSession = () => Promise.all([api.me(), api.collections(), api.stats()]);
function applySession([me, collections, stats]) {
  state.user = me.username;
  state.admin = me.admin;
  state.noAuth = me.noAuth;
  state.collections = collections;
  state.stats = stats;
  state.ready = true;
  renderAccountMenu();
  renderNav();
}

// Everything from the server: on load, after signing in or out, after an edit.
async function render() {
  const seq = ++drawSeq;
  forget();
  const session = await loadSession();
  if (seq !== drawSeq) return;
  applySession(session);
  await draw(currentRoute(), seq);
  warmSoon();
}

// A link was followed.
async function navigate() {
  if (!state.ready) return render();
  const seq = ++drawSeq;
  const from = state.route, to = currentRoute();
  const reused = routePaths(to).filter(p => seen.has(p));
  renderAccountMenu();
  renderNav();
  await draw(to, seq);
  if (seq === drawSeq) warmSoon();
  if (from && from.name === 'mine' && to.name === 'mine') return;   // the same list, filtered
  await revalidate(to, seq, reused);
}

function routePaths(r) {
  if (r.name === 'collection')
    return ['items', 'categories', 'franchises'].map(k => `/api/${k}?series=${encodeURIComponent(r.code)}`);
  const mine = state.user ? ['/api/items?marked=1'] : [];
  if (r.name === 'landing') return ['/api/items?new=1', ...mine];
  return r.name === 'mine' ? mine : [];
}

async function draw(r, seq) {
  // Opening a collection whose list is not here yet: show its page without the
  // items rather than leave the previous page standing as if nothing was tapped.
  const opening = r.name === 'collection' && !(state.route && state.route.code === r.code);
  const waiting = opening && setTimeout(() => {
    if (seq !== drawSeq) return;
    state.route = r;
    renderWaiting(byCode(r.code));
  }, 120);
  let data;
  try {
    data = await Promise.all(routePaths(r).map(p =>
      p.startsWith('/api/franchises') || p === '/api/items?new=1' ? load(p).catch(() => []) : load(p)));
  } finally { clearTimeout(waiting); }
  if (seq !== drawSeq) return;
  state.route = r;
  if (r.name !== 'mine') state.mineFilter = null;
  if (r.name === 'collection') { showCollection(r.code, ...data); return; }
  document.documentElement.style.setProperty('--primary', '#e8467a');
  if (r.name === 'login' || r.name === 'register') {
    if (state.user) go('#/');
    else if (r.name === 'login') renderLogin();
    else renderRegister(r.invite);
  } else if (r.name === 'landing') {
    renderLanding(data[0], data[1] || []);
  } else if (!state.user) {
    renderLogin();            // in place, so signing in shows what was asked for
  } else if (r.name === 'settings') {
    await renderSettings(seq);
  } else {
    renderMine(data[0], r.filter);
  }
}

// The page was drawn from what this tab already had. Ask the server for the
// same things and draw again only if the answers differ: a scrape ran, another
// device marked something, or the session ended.
async function revalidate(r, seq, paths) {
  const gen = seenGen;
  let session, fresh;
  try { [session, ...fresh] = await Promise.all([loadSession(), ...paths.map(p => api.fetch(p))]); }
  catch { return; }
  if (seq !== drawSeq || gen !== seenGen) return;
  const [me] = session;
  if (me.username !== state.user || me.admin !== state.admin || me.noAuth !== state.noAuth) return render();
  const same = (a, b) => JSON.stringify(a) === JSON.stringify(b);
  const sameLists = fresh.every((d, i) => same(d, seen.get(paths[i])));
  const sameCounts = same(session[1], state.collections) && same(session[2], state.stats);
  if (sameLists && sameCounts) return;
  applySession(session);
  fresh.forEach((d, i) => seen.set(paths[i], d));
  if (sameLists && r.name !== 'landing') return;
  // Not under someone's hands: the next page change picks it up.
  if (!$('view-bg').hidden || !$('modal-bg').hidden || document.activeElement.matches('input, textarea, select')) return;
  await draw(r, seq);
}

function renderNav() {
  const cur = currentRoute();
  const mineActive = cur.name === 'mine' ? 'active' : '';
  const seriesHTML = state.collections.map(c => {
    const active = cur.name === 'collection' && cur.code === c.code;
    const total = (state.stats[c.code] && state.stats[c.code].total) || 0;
    return `<a href="#/${c.slug}" class="${active ? 'active' : ''}" style="--accent:${c.color}">${c.code}<span class="nav-n">${total}</span></a>`;
  }).join('');
  $('seriesnav').innerHTML = !state.user ? seriesHTML :
    `<a href="#/mine" class="${mineActive}" style="--accent:#e8467a">★ 我的</a>` + seriesHTML;
  $('set-link').classList.toggle('active', cur.name === 'settings');
  // keep the active series visible in the horizontal-scroll nav (mobile)
  const act = $('seriesnav').querySelector('a.active');
  if (act) act.scrollIntoView({ inline: 'center', block: 'nearest' });
}

// ---------- login ----------
function renderAccountMenu() {
  $('topbar').hidden = false;
  $('login-btn').hidden = !!state.user || currentRoute().name === 'login';
  $('me-menu').hidden = !state.user;
  $('me-menu').open = false;
  // Without accounts the same menu hangs from a gear and has nobody to name.
  $('me-avatar').classList.toggle('gear', state.noAuth);
  $('me-avatar').textContent = state.noAuth ? '⚙' : [...state.user].slice(0, 1).join('').toUpperCase();
  $('me-name').textContent = state.user;
  $('me-name').hidden = $('logout-btn').hidden = state.noAuth;
  if (state.user) localStorage.removeItem('visitor');
  else localStorage.setItem('visitor', '1');
  applyTheme();
}
$('login-btn').onclick = () => { state.returnTo = location.hash; go('#/login'); };
$('logout-btn').onclick = async () => { await api.logout(); closeView(); closeModal(); go('#/'); };
$('set-link').onclick = () => { $('me-menu').open = false; };
document.addEventListener('click', e => { if (!$('me-menu').contains(e.target)) $('me-menu').open = false; });
document.addEventListener('keydown', e => {
  if (e.key !== 'Escape' || !$('me-menu').open) return;
  $('me-menu').open = false;
  $('me-avatar').focus();
});

async function signedIn() {
  const back = state.returnTo;
  state.returnTo = '';
  const at = currentRoute().name;
  if (at === 'login' || at === 'register') go(back || '#/');
  else await render();
}

// Real forms with named fields and autocomplete hints: that is what lets a
// password manager recognise them, fill them in and offer to save.
function wireForm(id, submit) {
  const form = $(id), err = form.querySelector('.err');
  form.onsubmit = async e => {
    e.preventDefault();
    const btn = form.querySelector('button.primary');
    err.textContent = '';
    btn.disabled = true;
    try { await submit(Object.fromEntries(new FormData(form))); }
    catch (e2) { err.textContent = e2.message; }
    finally { btn.disabled = false; }
  };
}

function checkNewPassword(f) {
  if ([...f.password].length < 8) throw new Error('密码至少 8 位');
  if (f.password !== f.repeat) throw new Error('两次输入的密码不一致');
}

function renderLogin() {
  document.title = `登录 · ${SITE_NAME}`;
  $('main').innerHTML = `
    <form class="login" id="login-form">
      <h1>登录</h1>
      <input name="username" type="text" placeholder="用户名" aria-label="用户名" autocomplete="username" autocapitalize="none" spellcheck="false" required>
      <input name="password" type="password" placeholder="密码" aria-label="密码" autocomplete="current-password" required>
      <button class="primary">登录</button>
      ${passkeysWork() ? '<div class="or">或</div><button type="button" id="l-passkey">🔑 使用 Passkey 登录</button>' : ''}
      <div class="err" role="alert"></div>
    </form>`;
  wireForm('login-form', async f => {
    await api.login(f.username, f.password);
    await signedIn();
  });
  const pk = $('l-passkey');
  if (pk) pk.onclick = async () => {
    const err = $('login-form').querySelector('.err');
    err.textContent = '';
    pk.disabled = true;
    try { await passkeyLogin(); await signedIn(); }
    catch (e) { err.textContent = e.message; }
    finally { pk.disabled = false; }
  };
  $('login-form').elements.username.focus();
}

function renderRegister(invite) {
  document.title = `注册 · ${SITE_NAME}`;
  $('main').innerHTML = `
    <form class="login" id="register-form">
      <h1>注册</h1>
      <input name="invite" type="${invite ? 'hidden' : 'text'}" placeholder="邀请码" aria-label="邀请码" autocomplete="off" value="${escapeAttr(invite)}" required>
      <input name="username" type="text" placeholder="用户名" aria-label="用户名" autocomplete="username" autocapitalize="none" spellcheck="false" maxlength="32" required>
      <input name="password" type="password" placeholder="密码（至少 8 位）" aria-label="密码" autocomplete="new-password" required>
      <input name="repeat" type="password" placeholder="再次输入密码" aria-label="再次输入密码" autocomplete="new-password" required>
      <button class="primary">注册</button>
      <div class="err" role="alert"></div>
    </form>`;
  wireForm('register-form', async f => {
    checkNewPassword(f);
    await api.register({ invite: f.invite.trim(), username: f.username, password: f.password });
    await signedIn();
  });
}

// ---------- passkey ----------
// Browsers offer passkeys only on https and localhost, and never for a bare IP
// address, so the page opened over the LAN address has none.
const passkeysWork = () => window.isSecureContext && 'PublicKeyCredential' in window
  && !/^[\d.]+$|:/.test(location.hostname);

const fromB64 = s => Uint8Array.from(atob(s.replace(/-/g, '+').replace(/_/g, '/')), c => c.charCodeAt(0));
const toB64 = buf => btoa(String.fromCharCode(...new Uint8Array(buf)))
  .replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');

// Asks the device. The two directions are converted by hand rather than with
// credential.toJSON(): password-manager extensions that stand in for the
// device return objects without it.
async function askDevice(kind, options) {
  const o = { ...options, challenge: fromB64(options.challenge) };
  if (o.user) o.user = { ...o.user, id: fromB64(o.user.id) };
  for (const k of ['excludeCredentials', 'allowCredentials']) {
    if (o[k]) o[k] = o[k].map(c => ({ ...c, id: fromB64(c.id) }));
  }
  const started = Date.now();
  let cred;
  try {
    cred = await navigator.credentials[kind]({ publicKey: o });
    if (!cred) throw new DOMException('', 'NotAllowedError');
  } catch (e) {
    const timedOut = o.timeout && Date.now() - started >= o.timeout - 1000;
    throw new Error({
      InvalidStateError: '这台设备上已有此账号的 Passkey',
      SecurityError: '当前网址不支持 Passkey',
      NotAllowedError: timedOut ? '已超时' : '已取消',
      AbortError: '已取消',
    }[e.name] || `Passkey 不可用: ${e.message || e.name}`);
  }
  const r = cred.response, response = {};
  for (const k of ['clientDataJSON', 'attestationObject', 'authenticatorData', 'signature', 'userHandle']) {
    if (r[k]) response[k] = toB64(r[k]);
  }
  if (r.getTransports) response.transports = r.getTransports();
  return { id: cred.id, rawId: toB64(cred.rawId), type: cred.type, response, clientExtensionResults: {} };
}

async function passkeyLogin() {
  const { id, options } = await api.fetch('/api/auth/passkey/begin', { method: 'POST' });
  const cred = await askDevice('get', options);
  await api.fetch(`/api/auth/passkey/finish?id=${encodeURIComponent(id)}`, { method: 'POST', body: cred });
}

async function passkeyAdd(label) {
  const { id, options } = await api.fetch('/api/account/passkeys/begin', { method: 'POST' });
  const cred = await askDevice('create', options);
  await api.fetch('/api/account/passkeys/finish?' + new URLSearchParams({ id, label }), { method: 'POST', body: cred });
}

// ---------- theme ----------
// 'light' or 'dark' once picked in the menu, nothing while it follows the
// system. Visitors have no menu, so theirs always follows; a pick made on this
// device stays stored for the next sign-in. The script in index.html applies
// the same rule before the first paint.
const systemDark = matchMedia('(prefers-color-scheme: dark)');
function applyTheme() {
  const pick = localStorage.getItem('visitor') ? '' : localStorage.getItem('theme') || '';
  const dark = pick ? pick === 'dark' : systemDark.matches;
  document.documentElement.setAttribute('data-theme', dark ? 'dark' : 'light');
  for (const b of $('theme-pick').children) {
    b.classList.toggle('active', b.dataset.pick === pick);
    b.setAttribute('aria-pressed', b.dataset.pick === pick);
  }
}
$('theme-pick').onclick = e => {
  const b = e.target.closest('button');
  if (!b) return;
  if (b.dataset.pick) localStorage.setItem('theme', b.dataset.pick);
  else localStorage.removeItem('theme');
  applyTheme();
};
systemDark.addEventListener('change', applyTheme);

// ---------- box printing ----------
// The scale is printed on the box but is not a field of its own in the official
// data: it is read out of the name, for display only. Some names use full-width
// digits. Names without one show none.
const scaleOf = m => ((m.name || '').normalize('NFKC').match(/1\/\d+/) || [''])[0];

// The strip across the front of a box: the grade large, the scale beside it.
const bandHTML = m => `<b>${escapeHtml(m.category || '')}</b><span>${scaleOf(m)}</span>`;

// Collection codes run from 4 to 11 characters and are set as large as their
// block allows. Widths are in em, for the condensed face: --em is the whole
// code, --word its longest word.
function codeWidth(code) {
  const em = t => [...t].reduce((n, ch) => n + (ch <= '~' ? .56 : 1.02), 0).toFixed(2);
  return `--em:${em(code)};--word:${Math.max(...code.split(' ').map(em))}`;
}

// ---------- landing (collection dashboard) ----------
// The dashboard's headline.
//
// Five flat tiles came first, then a big number pinned to the left with a
// count pinned to the right — which on a wide screen left a thousand pixels of
// nothing between them, and printed the owned count twice. The stats now run
// across the band, so the width carries content instead of a gap.
// One stat row, used by the dashboard hero and by every collection header.
// `lead` is the block that keeps its natural width on the left — the money, or
// the line's name — and the rest divide what remains, centred over their own
// labels. Centring matters: the numbers run one to three digits, and
// left-aligning them in equal columns leaves a different amount of air after
// each, which reads as a ragged edge down the middle of the band.
function statRowHTML(lead, stats, trailing = '') {
  const cell = ({ n, cls = '', label, href }) => {
    const body = `<div class="hs-n">${n}</div><div class="hs-l">${label}</div>`;
    return href ? `<a href="${href}" class="hs ${cls}">${body}</a>` : `<div class="hs ${cls}">${body}</div>`;
  };
  return `<div class="hero-stats">
    <div class="hs hs-lead">${lead}</div>
    ${stats.filter(Boolean).map(cell).join('')}
    ${trailing ? `<div class="hs hs-trail">${trailing}</div>` : ''}
  </div>`;
}

// A bar segmented by status, plus the share it represents.
function progressHTML(segments, label) {
  const bars = segments.filter(s => s.n).map(s =>
    `<i class="${s.cls}" style="width:${s.pct}%"></i>`).join('');
  return `<div class="hero-progress"><div class="hero-bar">${bars}</div><div class="hero-pct">${label}</div></div>`;
}

function heroHTML({ total, owned, onWay, wish, spent }) {
  const p = n => 100 * n / (total || 1);
  return `
  <div class="hero">
    ${statRowHTML(
      `<div class="hs-n hs-money">${spent ? fmtPrice(spent) : '¥0'}</div><div class="hs-l">已投入</div>`,
      [
        { n: owned, cls: 'own', label: '已拥有', href: '#/mine/owned' },
        { n: onWay, cls: 'way', label: '未到货', href: '#/mine/ordered' },
        { n: wish, cls: 'want', label: '想要', href: '#/mine/wishlist' },
        { n: total, cls: 'all', label: '收录' },
      ])}
    ${progressHTML(
      [{ n: owned, cls: 'own', pct: p(owned) },
       { n: onWay, cls: 'way', pct: p(onWay) },
       { n: wish, cls: 'want', pct: p(wish) }],
      `${p(owned).toFixed(1)}% 已拥有`)}
  </div>`;
}

// fresh: what was added to the catalogue lately. items: everything owned or wanted.
function renderLanding(fresh, items) {
  document.title = SITE_NAME;
  const marked = new Set(items.map(m => m.id));
  state.items = items.concat(fresh.filter(m => !marked.has(m.id)));   // so openView can find them
  state.col = null;

  const owned = items.filter(m => isOwned(m.status));
  const wish = items.filter(m => m.status === 'wishlist');
  const onWay = items.filter(m => m.status === 'ordered');
  const spent = owned.reduce((n, m) => n + parsePrice(m.price), 0);
  let total = 0;
  for (const c of state.collections) total += (state.stats[c.code] || {}).total || 0;

  const today = new Date().toISOString().slice(0, 10);
  // Ordered items belong here too — they are the ones genuinely on the way.
  const upcoming = wish.concat(onWay).filter(m => m.releaseDate && m.releaseDate > today)
    .sort((a, b) => (a.releaseDate || '').localeCompare(b.releaseDate || ''));

  // Each collection is the side of a box, and together they make a pile.
  const pile = state.collections.map(c => {
    const st = state.stats[c.code] || {};
    const own = (st.sealed || 0) + (st.wip || 0) + (st.done || 0);
    const tot = st.total || 0;
    return `
      <a href="#/${c.slug}" class="box-side" style="--accent:${c.color};${codeWidth(c.code)}">
        <div class="code">${escapeHtml(c.code)}</div>
        <div class="info">
          <div class="tagline"><span>${escapeHtml(c.name)}</span>${c.tagline ? `<span class="dot"> · </span><span>${escapeHtml(c.tagline)}</span>` : ''}</div>
          <div class="row"><span>收录 <b>${tot}</b></span>${state.user ? `<span>已拥有 <b>${own}</b></span><span>未到货 <b>${st.ordered || 0}</b></span><span>想要 <b>${st.wishlist || 0}</b></span>` : ''}</div>
        </div>
        <div class="art">${(c.covers || []).map(u => `<img src="${escapeAttr(thumbURL(u))}" loading="lazy" decoding="async" alt="">`).join('')}</div>
        ${state.user ? `<div class="progress"><div class="bar" style="width:${tot ? 100 * own / tot : 0}%"></div></div>` : ''}
      </a>`;
  }).join('');

  const row = (title, count, cards, cls = '') => count ? `
    <div class="dash-sec">
      <div class="dash-sec-h">${title} <span>${count}</span></div>
      <div class="upcoming-row${cls}">${cards.join('')}</div>
    </div>` : '';
  // They come from every collection, so each says which.
  const card = (m, chip, lead) => `
    <div class="upcoming-card" data-id="${escapeAttr(m.id)}" style="--accent:${(byCode(m.series) || {}).color}">
      <div class="uc-photo${m.photoUrl ? '' : ' noimg'}">${m.photoUrl ? `<img src="${escapeAttr(thumbURL(m.photoUrl))}" loading="lazy" decoding="async" alt="">` : ''}${chip}</div>
      <div class="uc-band">${escapeHtml(m.series)}</div>
      <div class="uc-name">${escapeHtml(m.nameZh || m.name)}</div>
      <div class="uc-meta">${lead}<b>${fmtPrice(m.price)}</b></div>
    </div>`;
  const upcomingHTML = row('即将发售 · 想要与未到货', upcoming.length, upcoming.slice(0, 12).map(m =>
    card(m, m.isNew ? '<span class="new-chip">新商品</span>' : '', `<span class="uc-date">${escapeHtml(m.releaseDate)}</span>`)));
  // Latest arrivals first.
  const newHTML = row('新商品', fresh.length, fresh.slice().sort((a, b) => b.createdAt - a.createdAt).map(m =>
    card(m, '', `<span>${escapeHtml(m.releaseDate || '')}</span>`)), ' all');

  $('main').innerHTML = `<div class="landing dash">
    <h1>${state.user ? '我的收藏库' : '商品目录'}</h1>
    ${state.user ? heroHTML({ total, owned: owned.length, onWay: onWay.length, wish: wish.length, spent }) : ''}
    ${upcomingHTML}
    ${newHTML}
    <div class="pile">${pile}</div>
  </div>`;
  $('main').querySelectorAll('.upcoming-card').forEach(el => { el.onclick = () => openView(el.dataset.id); });
}

// ---------- my collection (aggregate across all series) ----------
function parsePrice(s) {
  const digits = String(s || '').replace(/[^\d]/g, '');
  return digits ? parseInt(digits, 10) : 0;
}
// price is stored as a bare number; display as ¥ with thousands separators
function fmtPrice(s) {
  const n = parsePrice(s);
  return n ? '¥' + n.toLocaleString('ja-JP') : '';
}

function renderMine(items, key) {
  const filter = MINE_FILTERS.find(f => f.key === key);
  document.title = (key ? filter.label + ' · ' : '') + `我的收藏 · ${SITE_NAME}`;
  state.items = items;        // so openView can find them
  state.col = null;

  const spent = items.filter(m => isOwned(m.status)).reduce((n, m) => n + parsePrice(m.price), 0);
  const today = new Date().toISOString().slice(0, 10);
  const shown = items.filter(m => filter.has(m.status));

  // group by collection, in nav order
  const order = state.collections.map(c => c.code);
  const byColl = {};
  for (const m of shown) (byColl[m.series] = byColl[m.series] || []).push(m);
  const rank = { done: 0, wip: 1, sealed: 2, ordered: 3, wishlist: 4, none: 5 };
  const sections = order.filter(code => byColl[code]).map(code => {
    const col = byCode(code) || { code, type: 'kit', color: '#e8467a' };
    const list = byColl[code].slice().sort((a, b) => (rank[a.status] - rank[b.status]) || (b.releaseDate || '').localeCompare(a.releaseDate || ''));
    return `<div class="family" style="--accent:${col.color}">
      <h2 class="family-title"><b>${escapeHtml(col.code)}</b><span>${list.length}</span></h2>
      <div class="grid">${list.map(m => cardHTML(m, col.type, today)).join('')}</div>
    </div>`;
  }).join('');

  $('main').innerHTML = `<div class="series-page" style="--accent:var(--primary)">
    <div class="col-head">
      ${statRowHTML('<h1>我的收藏</h1>', [{ n: fmtPrice(spent) || '¥0', label: '已投入' }])}
    </div>
    <nav class="mine-filter" aria-label="状态">
      ${MINE_FILTERS.map(f => `<a href="#/mine${f.key && '/' + f.key}" class="pill${f === filter ? ' active' : ''}"${f === filter ? ' aria-current="page"' : ''}>${f.label}<span class="count">${items.filter(m => f.has(m.status)).length}</span></a>`).join('')}
    </nav>
    ${shown.length ? sections : '<div class="empty">暂无收藏</div>'}
  </div>`;
  $('main').querySelectorAll('.card').forEach(el => { el.onclick = () => openView(el.dataset.id); });
  mountImages($('main'));   // cardHTML only sets data-src
  const pills = $('main').querySelector('.mine-filter');
  const on = pills.querySelector('.active');
  pills.scrollLeft = on.offsetLeft - (pills.clientWidth - on.offsetWidth) / 2;
  // Another status is another list: start at its top. The same one again means
  // an item was just changed, and the page should stay where it was.
  if (state.mineFilter !== key) window.scrollTo(0, 0);
  state.mineFilter = key;
}

// ---------- 设置 ----------
// Presets rather than a free-text duration: the field is a Go duration string
// and a typo would silently disable the scheduler.
const INTERVALS = [
  { v: '', l: '关闭' },
  { v: '24h', l: '每天' },
  { v: '72h', l: '每 3 天' },
  { v: '168h', l: '每周' },
  { v: '336h', l: '每 2 周' },
  { v: '720h', l: '每 30 天' },
];

function fmtTime(unix) {
  if (!unix) return '暂无';
  const d = new Date(unix * 1000);
  const p = n => String(n).padStart(2, '0');
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`;
}

function fmtSize(bytes) {
  if (bytes < 1024) return bytes + ' B';
  if (bytes < 1024 * 1024) return (bytes / 1024).toFixed(0) + ' KB';
  return (bytes / 1024 / 1024).toFixed(1) + ' MB';
}

function backupListHTML(list) {
  if (!list || !list.length) return '<span class="set-label"><small>暂无备份</small></span>';
  return `<div class="bk-items">${list.map(b => `
    <a class="bk-item" href="/api/backups/${encodeURIComponent(b.name)}" download>
      <span class="bk-when">${fmtTime(b.taken)}</span>
      <span class="bk-size">${fmtSize(b.size)}</span>
      <span class="bk-dl">下载 ↓</span>
    </a>`).join('')}</div>`;
}

function intervalSelect(id, cur) {
  const known = INTERVALS.some(i => i.v === cur);
  return `<select id="${id}">${INTERVALS.map(i =>
    `<option value="${i.v}" ${i.v === (known ? cur : '') ? 'selected' : ''}>${i.l}</option>`).join('')}</select>`;
}

// ---------- 账号 ----------
function accountHTML() {
  return `
    <div class="set-card">
      <div class="set-title">账号</div>
      <div class="set-row">
        <div class="set-label"><b>用户名</b></div>
        <span>${escapeHtml(state.user)}</span>
      </div>
      <div class="set-row">
        <div class="set-label"><b>密码</b></div>
        <span class="set-state" id="pw-state"></span>
        <button id="pw-open">修改</button>
      </div>
      <form class="set-form" id="pw-form" hidden>
        <input name="username" type="text" autocomplete="username" value="${escapeAttr(state.user)}" hidden>
        <input name="current" class="set-text" type="password" placeholder="当前密码" aria-label="当前密码" autocomplete="current-password" required>
        <input name="password" class="set-text" type="password" placeholder="新密码（至少 8 位）" aria-label="新密码" autocomplete="new-password" required>
        <input name="repeat" class="set-text" type="password" placeholder="再次输入新密码" aria-label="再次输入新密码" autocomplete="new-password" required>
        <div class="set-actions"><span class="err" role="alert"></span><button class="primary">保存</button></div>
      </form>
    </div>

    <div class="set-card">
      <div class="set-title">Passkey</div>
      <div id="pk-list"></div>
      ${passkeysWork() ? `<form class="set-actions" id="pk-form">
        <input id="pk-label" class="set-text" type="text" maxlength="40" placeholder="如：Mac Touch ID / iPhone" aria-label="名称" autocomplete="off">
        <button id="pk-add">＋ 添加 Passkey</button>
      </form>` : '<div class="set-row"><div class="set-label"><small>当前网址不支持 Passkey</small></div></div>'}
      <div class="set-state set-line" id="pk-state" role="status"></div>
    </div>
    ${state.admin ? `
    <div class="set-card">
      <div class="set-title">邀请</div>
      <div id="inv-list"></div>
      <div class="set-actions">
        <span class="set-state" id="inv-state" role="status"></span>
        <button id="inv-new">生成邀请链接</button>
      </div>
    </div>` : ''}`;
}

function wireAccount() {
  $('pw-open').onclick = () => {
    $('pw-form').hidden = !$('pw-form').hidden;
    $('pw-state').textContent = '';
    if (!$('pw-form').hidden) $('pw-form').elements.current.focus();
  };
  wireForm('pw-form', async f => {
    checkNewPassword(f);
    await api.changePassword(f.current, f.password);
    $('pw-form').reset();
    $('pw-form').hidden = true;
    $('pw-state').textContent = '已保存 ✓';
    $('pw-state').className = 'set-state ok';
  });

  const say = (id, text, cls = '') => { const el = $(id); if (el) { el.textContent = text; el.classList.remove('ok', 'err'); if (cls) el.classList.add(cls); } };

  const paintPasskeys = async () => {
    const list = await api.passkeys();
    if (!$('pk-list')) return;
    $('pk-list').innerHTML = list.map(k => `
      <div class="set-row">
        <div class="set-label"><b>${escapeHtml(k.label)}</b>
          <small class="set-when">添加于 ${fmtTime(k.createdAt)} · 上次使用 ${fmtTime(k.lastUsedAt)}</small></div>
        <button class="ghost-sm" data-id="${escapeAttr(k.id)}">删除</button>
      </div>`).join('') || '<div class="set-row"><div class="set-label"><small>暂无 Passkey</small></div></div>';
    $('pk-list').querySelectorAll('button').forEach(b => {
      b.onclick = async () => {
        if (!confirm('确认删除此 Passkey？')) return;
        try { await api.delPasskey(b.dataset.id); say('pk-state', ''); await paintPasskeys(); }
        catch (e) { say('pk-state', '失败: ' + e.message, 'err'); }
      };
    });
  };
  paintPasskeys().catch(e => say('pk-state', '读取失败: ' + e.message, 'err'));
  if ($('pk-form')) $('pk-form').onsubmit = async e => {
    e.preventDefault();
    $('pk-add').disabled = true;
    say('pk-state', '');
    try {
      await passkeyAdd($('pk-label').value.trim());
      $('pk-label').value = '';
      say('pk-state', '已添加 ✓', 'ok');
      await paintPasskeys();
    } catch (e2) { say('pk-state', e2.message, 'err'); }
    finally { if ($('pk-add')) $('pk-add').disabled = false; }
  };

  if (!$('inv-list')) return;
  const paintInvites = async () => {
    const list = await api.invites();
    if (!$('inv-list')) return;
    $('inv-list').innerHTML = list.map(v => v.usedBy
      ? `<div class="set-row"><div class="set-label"><b>${escapeHtml(v.usedBy)}</b><small class="set-when">注册于 ${fmtTime(v.usedAt)}</small></div></div>`
      : `<div class="set-row inv">
          <input class="set-text" readonly aria-label="邀请链接" value="${escapeAttr(`${location.origin}/#/register?invite=${v.code}`)}">
          <button class="ghost-sm" data-act="copy">复制</button>
          <button class="ghost-sm" data-act="del" data-code="${escapeAttr(v.code)}">删除</button>
        </div>`).join('') || '<div class="set-row"><div class="set-label"><small>暂无邀请</small></div></div>';
    $('inv-list').querySelectorAll('.inv').forEach(row => {
      const input = row.querySelector('input');
      row.querySelector('[data-act=copy]').onclick = async () => {
        input.select();
        // The clipboard API exists only on https; over the LAN address the
        // older call still works on the selection just made.
        try { await navigator.clipboard.writeText(input.value); } catch { document.execCommand('copy'); }
        say('inv-state', '已复制 ✓', 'ok');
      };
      const del = row.querySelector('[data-act=del]');
      del.onclick = async () => {
        try { await api.delInvite(del.dataset.code); say('inv-state', ''); await paintInvites(); }
        catch (e) { say('inv-state', '失败: ' + e.message, 'err'); }
      };
    });
  };
  paintInvites().catch(e => say('inv-state', '读取失败: ' + e.message, 'err'));
  $('inv-new').onclick = async () => {
    try { await api.createInvite(); say('inv-state', ''); await paintInvites(); }
    catch (e) { say('inv-state', '失败: ' + e.message, 'err'); }
  };
}

async function renderSettings(seq) {
  document.title = `设置 · ${SITE_NAME}`;
  state.col = null;
  const account = state.noAuth ? '' : accountHTML();
  if (!state.admin) {
    $('main').innerHTML = `<div class="landing settings"><h1>设置</h1>${account}</div>`;
    wireAccount();
    return;
  }
  let cfg, backups = [];
  try {
    [cfg, backups] = await Promise.all([api.settings(), api.backups().catch(() => [])]);
  } catch (e) {
    if (seq !== drawSeq || e.signedOut) return;
    $('main').innerHTML = `<div class="landing"><h1>设置</h1><div class="empty">读取失败: ${escapeHtml(e.message)}</div></div>`;
    return;
  }
  if (seq !== drawSeq) return;

  const when = (last, next) => `上次 ${fmtTime(last)} · 下次 ${fmtTime(next)}`;

  $('main').innerHTML = `<div class="landing settings">
    <h1>设置</h1>
    ${account}
    <div class="set-card">
      <div class="set-title">自动更新</div>
      <div class="set-row">
        <div class="set-label"><b>增量</b>
          <small class="set-when">${when(cfg.lastRun, cfg.nextRun)}</small></div>
        ${intervalSelect('s-interval', cfg.autoInterval)}
      </div>
      <div class="set-row">
        <div class="set-label"><b>全量</b>
          <small class="set-when">${when(cfg.lastFullRun, cfg.nextFullRun)}</small></div>
        ${intervalSelect('s-full', cfg.fullInterval)}
      </div>
      <div class="set-row set-progress" id="s-progress" hidden>
        <div class="prog-wrap">
          <div class="prog-text" id="s-progress-text"></div>
          <div class="prog-track"><div class="prog-bar" id="s-progress-bar"></div></div>
          <div class="prog-fail" id="s-progress-fail" hidden></div>
        </div>
      </div>
      <div class="set-row">
        <div class="set-label"><b>作品标注</b></div>
        <button id="s-retag">重新标注</button>
      </div>
      <div class="set-actions">
        <span class="set-state" id="r-state"></span>
        ${refreshBtnHTML('')}
      </div>
    </div>

    <div class="set-card">
      <div class="set-title">推送通知</div>
      <div class="set-row">
        <div class="set-label"><b>主题</b><small>留空即关闭</small></div>
        <input id="s-ntfy-topic" class="set-text" type="text" value="${escapeAttr(cfg.ntfyTopic || '')}">
      </div>
      <div class="set-row">
        <div class="set-label"><b>服务器</b></div>
        <input id="s-ntfy-server" class="set-text" type="text" placeholder="https://ntfy.sh" value="${escapeAttr(cfg.ntfyServer || '')}">
      </div>
      <div class="set-row">
        <div class="set-label"><b>令牌</b></div>
        <input id="s-ntfy-token" class="set-text" type="password" autocomplete="new-password"
               placeholder="${cfg.ntfyTokenSet ? '已设置' : '未设置'}">
        ${cfg.ntfyTokenSet ? '<button id="n-clear" class="ghost-sm">清除</button>' : ''}
      </div>
      <div class="set-actions">
        <span class="set-state" id="n-state"></span>
        <button id="n-test">发送测试</button>
      </div>
    </div>

    <div class="set-card">
      <div class="set-title">自动备份</div>
      <div class="set-row">
        <div class="set-label"><b>周期</b>
          <small class="set-when">${when(cfg.lastBackup, cfg.nextBackup)}</small></div>
        ${intervalSelect('s-backup', cfg.backupInterval)}
      </div>
      <div class="set-row">
        <div class="set-label"><b>保留份数</b></div>
        <input id="s-keep" type="number" min="1" max="365" value="${cfg.backupKeep || 14}">
      </div>
      <div class="set-actions">
        <span class="set-state" id="b-state"></span>
        <button id="b-now">立即备份</button>
      </div>
      <div class="set-row backup-list" id="b-list">${backupListHTML(backups)}</div>
    </div>

    <div class="set-save">
      <span class="set-state" id="s-state"></span>
      <button id="s-save" class="primary">保存</button>
    </div>
  </div>`;

  if (account) wireAccount();

  // One save for these cards, because one save is what actually happens: the API
  // writes every field, so two buttons would only look like they wrote
  // different halves.
  const collect = () => ({
    autoInterval: $('s-interval').value,
    fullInterval: $('s-full').value,
    backupInterval: $('s-backup').value,
    backupKeep: Math.max(1, Math.min(365, +$('s-keep').value || 14)),
    ntfyTopic: $('s-ntfy-topic').value.trim(),
    ntfyServer: $('s-ntfy-server').value.trim(),
    // Absent leaves the stored token alone — the page never receives it, so it
    // cannot echo it back. Clearing is the 清除 button, not a magic value.
    ...($('s-ntfy-token').value ? { ntfyToken: $('s-ntfy-token').value } : {}),
  });

  const save = async (stateEl) => {
    const st = $(stateEl);
    st.textContent = '保存中…'; st.className = 'set-state';
    try {
      await api.saveSettings(collect());
      st.textContent = '已保存 ✓'; st.className = 'set-state ok';
      return true;
    } catch (e) {
      st.textContent = '失败: ' + e.message; st.className = 'set-state err';
      return false;
    }
  };

  $('s-save').onclick = async () => { if (await save('s-state')) setTimeout(() => render(), 800); };

  if ($('n-clear')) $('n-clear').onclick = async () => {
    const st = $('n-state');
    st.textContent = '清除中…'; st.className = 'set-state';
    try {
      await api.saveSettings({ ...collect(), ntfyToken: '' });
      st.textContent = '已清除 ✓'; st.className = 'set-state ok';
      setTimeout(() => render(), 700);
    } catch (e) { st.textContent = '失败: ' + e.message; st.className = 'set-state err'; }
  };

  $('n-test').onclick = async () => {
    const st = $('n-state');
    // Save first: testing what is on screen rather than what is stored would
    // pass on a token that was never persisted.
    st.textContent = '发送中…'; st.className = 'set-state';
    try {
      await api.saveSettings(collect());
      await api.testNtfy();
      st.textContent = '已发送 ✓'; st.className = 'set-state ok';
    } catch (e) {
      st.textContent = '失败: ' + e.message; st.className = 'set-state err';
    }
  };

  $('s-retag').onclick = async () => {
    const st = $('r-state');
    st.textContent = '标注中…'; st.className = 'set-state';
    try {
      await api.retagFranchises();
      st.textContent = '已开始 ✓'; st.className = 'set-state ok';
    } catch (e) {
      st.textContent = '失败: ' + e.message; st.className = 'set-state err';
    }
  };

  $('b-now').onclick = async () => {
    const st = $('b-state');
    st.textContent = '备份中…'; st.className = 'set-state';
    try {
      await api.runBackup();
      st.textContent = '已备份 ✓'; st.className = 'set-state ok';
      $('b-list').innerHTML = backupListHTML(await api.backups());
    } catch (e) {
      st.textContent = '失败: ' + e.message; st.className = 'set-state err';
    }
  };
  wireRefresh();
}

// ---------- collection page ----------
function showCollection(code, items, cats, frs) {
  state.col = byCode(code);
  state.items = items;
  state.cats = cats;
  state.franchises = frs;
  if (state.filter.category !== 'all' && !cats.includes(state.filter.category)) state.filter.category = 'all';
  if (state.filter.franchise !== 'all' && !frs.includes(state.filter.franchise)) state.filter.franchise = 'all';
  if (!state.user) state.filter.status = 'all';
  if (!items.some(m => m.isNew)) state.filter.isNew = false;
  renderCollectionPage();
}

function statusCounts() {
  const c = { all: state.items.length, none: 0, wishlist: 0, ordered: 0, sealed: 0, wip: 0, done: 0 };
  for (const m of state.items) c[m.status] = (c[m.status] || 0) + 1;
  return c;
}

const ownedBarHTML = pct => progressHTML([{ n: pct, cls: 'own', pct }], `${pct.toFixed(1)}% 已拥有`);

// The head of a collection's page. counts: items by status, and all of them.
function colHeadHTML(col, counts) {
  const owned = counts.sealed + counts.wip + counts.done;   // in hand; see isOwned
  return `<div class="col-head">
        ${statRowHTML(
          `<h1>${escapeHtml(col.code)}</h1><div class="hs-l">${escapeHtml(col.name)}${col.tagline ? ' · ' + escapeHtml(col.tagline) : ''}</div>`,
          [
            ...(state.user ? [
              { n: owned, cls: 'own', label: '已拥有' },
              { n: counts.ordered, cls: 'way', label: '未到货' },
              { n: counts.wishlist, cls: 'want', label: '想要' },
            ] : []),
            { n: counts.all, cls: 'all', label: '收录' },
          ],
          `<span class="save-state" id="save-state"></span>
           <div class="view-toggle">
             <button data-v="grid" class="${state.view === 'grid' ? 'active' : ''}" aria-label="网格视图">▦</button>
             <button data-v="list" class="${state.view === 'list' ? 'active' : ''}" aria-label="列表视图">☰</button>
           </div>`)}
        ${state.user ? ownedBarHTML(counts.all ? 100 * owned / counts.all : 0) : ''}
      </div>`;
}

// A collection's page while its list is on the way: the head comes from the
// totals the tab already has, the items are blanks.
function renderWaiting(col) {
  document.documentElement.style.setProperty('--primary', col.color);
  document.title = `${col.code} · ${SITE_NAME}`;
  const st = state.stats[col.code] || {};
  const counts = { all: st.total || 0 };
  for (const k of ['wishlist', 'ordered', 'sealed', 'wip', 'done']) counts[k] = st[k] || 0;
  const list = state.view === 'list';
  const blank = list ? '<div class="row-item blank"></div>'
    : '<div class="card blank"><div class="photo"></div><div class="band"></div><div class="card-body"><div class="name"></div><div class="card-foot"></div></div></div>';
  $('main').innerHTML = `
    <div class="series-page" style="--accent:${col.color}" aria-busy="true" inert>
      ${colHeadHTML(col, counts)}
      <div class="filterbar"><div class="search-wrap"><input class="search" type="search" placeholder="🔍 搜索…"></div></div>
      <div class="grid${list ? ' list' : ''}">${blank.repeat(Math.min(counts.all, 24))}</div>
    </div>`;
}

function renderCollectionPage() {
  const col = state.col;
  document.documentElement.style.setProperty('--primary', col.color);
  document.title = `${col.code} · ${SITE_NAME}`;
  const counts = statusCounts();

  // category chip data (few categories → chips, not a dropdown)
  const catCounts = {};
  for (const m of state.items) catCounts[m.category] = (catCounts[m.category] || 0) + 1;
  const catChips = [{ k: 'all', l: '全部', n: state.items.length }]
    .concat(state.cats.map(c => ({ k: c, l: c, n: catCounts[c] || 0 })));
  $('main').innerHTML = `
    <div class="series-page" style="--accent:${col.color}">
      ${colHeadHTML(col, counts)}
      <div class="filterbar${state.filterOpen ? ' open' : ''}">
        <div class="search-wrap">
          <input id="search" class="search" type="search" placeholder="🔍 搜索…" value="${escapeAttr(state.filter.search)}">
          <button id="search-clear" class="search-clear${state.filter.search ? ' show' : ''}" type="button" aria-label="清空">✕</button>
        </div>
        <div class="chipset"><span class="pill${state.filter.isNew ? ' active' : ''}" id="new-only">新商品<span class="count">${state.items.filter(m => m.isNew).length}</span></span></div><span class="setdiv"></span>
        ${state.cats.length ? `<div class="chipset" id="cat-chips"><span class="setlbl">分类</span>
          ${catChips.map(c => `<span class="pill ${state.filter.category === c.k ? 'active' : ''}" data-cat="${escapeAttr(c.k)}">${escapeHtml(c.l)}<span class="count">${c.n}</span></span>`).join('')}
        </div><span class="setdiv"></span>` : ''}
        ${state.franchises && state.franchises.length ? `<div class="chipset" id="fr-wrap"><span class="setlbl">作品</span>
          <select id="fr-select" class="fr-select">
            <option value="all">全部</option>
            ${state.franchises.map(fr => `<option value="${escapeAttr(fr)}"${state.filter.franchise === fr ? ' selected' : ''}>${escapeHtml(fr)}</option>`).join('')}
          </select>
        </div><span class="setdiv"></span>` : ''}
        ${state.user ? `<div class="chipset" id="status-chips"><span class="setlbl">状态</span>
          ${statusSet(col.type).map(s => `<span class="pill ${state.filter.status === s.key ? 'active' : ''}" data-status="${s.key}">${s.label}<span class="count">${counts[s.key] ?? 0}</span></span>`).join('')}
        </div>` : ''}
      </div>
      <div class="filter-summary" id="filter-summary" hidden>
        <span id="filter-count"></span>
        <button id="filter-clear" class="ghost-sm">清除筛选</button>
      </div>
      <div id="filter-backdrop"${state.filterOpen ? ' class="show"' : ''}></div>
      <button id="filter-fab" aria-label="搜索与筛选">🔍${activeFilterCount() ? `<span class="fab-badge">${activeFilterCount()}</span>` : ''}</button>
      <div class="grid${state.view === 'list' ? ' list' : ''}" id="grid"></div>
      <div class="empty" id="empty" hidden>暂无匹配的商品</div>
    </div>`;
  wireToolbar();
  buildGrid();
}

// ---------- 手动更新 ----------
// A refresh runs on the server for minutes, so the button fires and forgets,
// then polls for progress. Only one run exists process-wide (the weekly job
// uses the same lock), so the button also reflects a scrape someone else —
// or the scheduler — started.

let scrapeTimer = null;

function refreshBtnHTML(slug) {
  // Two buttons, because the costs differ by two orders of magnitude: the
  // incremental pass reads a handful of listing pages, the full one opens
  // every item's detail page.
  return `<span class="refresh-group">
    <button class="refresh-btn" id="refresh-btn" data-slug="${escapeAttr(slug || '')}" data-mode="incremental"><span class="rb-icon">↻</span><span class="rb-label">检查更新</span></button>
    <button class="refresh-btn rb-full" id="refresh-full" data-slug="${escapeAttr(slug || '')}" data-mode="full">全量</button>
  </span>`;
}

// The settings page carries a full progress line; the button only needs to
// show that something is running.
function paintProgress(st) {
  const box = $('s-progress');
  if (!box) return;
  if (!st.running) { box.hidden = true; return; }
  const kind = st.mode === 'full' ? '全量' : '增量';
  const parts = [`${kind}更新中`];
  if (st.total) parts.push(`系列 ${st.completed + 1}/${st.total}`);
  if (st.current) parts.push(st.current);
  if (st.phase === 'listing') parts.push('读取列表页');
  if (st.phase === 'gallery') parts.push(`详情页 ${st.itemsDone}/${st.itemsAll}`);
  parts.push(`新商品 ${(st.newItems || []).length}`, `图片 ${st.photos || 0}`);
  $('s-progress-text').textContent = parts.join(' · ');

  // Two nested bars would be confusing; show whichever phase is finer-grained.
  let pct = st.total ? (st.completed / st.total) * 100 : 0;
  if (st.phase === 'gallery' && st.itemsAll) {
    pct = ((st.completed + st.itemsDone / st.itemsAll) / (st.total || 1)) * 100;
  }
  $('s-progress-bar').style.width = Math.min(100, Math.max(2, pct)) + '%';
  const fails = (st.failures || []).length;
  const fe = $('s-progress-fail');
  fe.hidden = !fails;
  if (fails) fe.textContent = `失败 ${fails}`;
  box.hidden = false;
}

function paintRefreshBtn(st) {
  const btn = $('refresh-btn');
  if (!btn) return;
  const full = $('refresh-full');
  if (full) full.disabled = !!st.running;
  paintProgress(st);
  const label = btn.querySelector('.rb-label');
  btn.classList.toggle('running', !!st.running);
  btn.disabled = !!st.running;
  if (st.running) {
    const scope = st.current ? ` · ${st.current}` : '';
    const prog = st.total ? ` ${st.completed + 1}/${st.total}` : '';
    const kind = st.mode === 'full' ? '全量' : '';
    label.textContent = `${kind}更新中${prog}${scope} · 图片 ${st.photos || 0}`;
  } else {
    label.textContent = '检查更新';
  }
}

function refreshDone(st) {
  const btn = $('refresh-btn');
  if (!btn) return;
  const full = $('refresh-full');
  if (full) full.disabled = false;
  paintProgress({ running: false });
  const label = btn.querySelector('.rb-label');
  btn.classList.remove('running');
  btn.disabled = false;
  const n = (st.newItems || []).length;
  const pics = st.photos || 0;
  if (st.err) {
    btn.classList.add('failed');
    label.textContent = '更新失败';
  } else {
    btn.classList.add('ok');
    label.textContent = `已更新 · 新商品 ${n} · 图片 ${pics}`;
  }
  // Let the result read for a moment, then settle back. A run that found
  // something re-renders, so the new items actually appear.
  setTimeout(() => {
    if (n || pics) { render(); return; }
    btn.classList.remove('ok', 'failed');
    paintRefreshBtn({ running: false });
  }, 2500);
}

function pollScrape() {
  clearTimeout(scrapeTimer);
  scrapeTimer = setTimeout(async () => {
    let st;
    try { st = await api.scrapeStatus(); } catch { return; }
    if (!$('refresh-btn')) return;   // navigated away
    if (st.running) { paintRefreshBtn(st); pollScrape(); }
    else refreshDone(st);
  }, 1500);
}

function wireRefresh() {
  const btn = $('refresh-btn');
  if (!btn) return;
  const start = async (el) => {
    if (el.dataset.mode === 'full' &&
        !confirm('确认开始全量更新？')) return;
    paintRefreshBtn({ running: true, mode: el.dataset.mode });
    try {
      paintRefreshBtn(await api.scrape(el.dataset.slug, el.dataset.mode));
    } catch (e) {
      // 409 = the weekly job (or another tab) got there first; just follow it.
      if (!/already running/i.test(e.message || '')) {
        btn.classList.add('failed');
        btn.querySelector('.rb-label').textContent = '启动失败';
        btn.disabled = false;
        return;
      }
    }
    pollScrape();
  };
  btn.onclick = () => start(btn);
  const full = $('refresh-full');
  if (full) full.onclick = () => start(full);
  // Pick up a run already in flight (weekly job, or started in another tab).
  api.scrapeStatus().then(st => { if (st.running) { paintRefreshBtn(st); pollScrape(); } }).catch(() => {});
}

function activeFilterCount() {
  return (state.filter.category !== 'all' ? 1 : 0)
       + (state.filter.franchise !== 'all' ? 1 : 0)
       + (state.filter.status !== 'all' ? 1 : 0)
       + (state.filter.isNew ? 1 : 0)
       + (state.filter.search.trim() ? 1 : 0);
}

// keep the FAB badge in sync without re-rendering the whole page
function updateFabBadge() {
  const fab = $('filter-fab');
  if (!fab) return;
  const n = activeFilterCount();
  let b = fab.querySelector('.fab-badge');
  if (n) {
    if (!b) { b = document.createElement('span'); b.className = 'fab-badge'; fab.appendChild(b); }
    b.textContent = n;
  } else if (b) {
    b.remove();
  }
}

function wireToolbar() {
  // mobile: FAB toggles the bottom-sheet filter panel; backdrop tap closes
  const fb = document.querySelector('.filterbar');
  const setOpen = v => {
    state.filterOpen = v;
    fb.classList.toggle('open', v);
    $('filter-backdrop').classList.toggle('show', v);
  };
  $('filter-fab').onclick = () => setOpen(!state.filterOpen);
  $('filter-backdrop').onclick = () => setOpen(false);

  const syncSearchUI = () => {
    $('search-clear').classList.toggle('show', !!$('search').value);
    updateFabBadge();
  };
  $('search').oninput = e => { state.filter.search = e.target.value; syncSearchUI(); applyFilter(); };
  $('search-clear').onclick = () => {
    $('search').value = '';
    state.filter.search = '';
    syncSearchUI();
    applyFilter();
    $('search').focus();
  };
  // clicking an already-active chip deselects it (back to "all")
  const catChipsEl = $('cat-chips');
  if (catChipsEl) catChipsEl.querySelectorAll('.pill').forEach(el => {
    el.onclick = () => {
      state.filter.category = (state.filter.category === el.dataset.cat) ? 'all' : el.dataset.cat;
      refreshChipActive();
      applyFilter();
    };
  });
  document.querySelectorAll('#status-chips .pill').forEach(el => {
    el.onclick = () => {
      state.filter.status = (state.filter.status === el.dataset.status) ? 'all' : el.dataset.status;
      refreshChipActive();
      applyFilter();
    };
  });
  $('new-only').onclick = () => {
    state.filter.isNew = !state.filter.isNew;
    refreshChipActive();
    applyFilter();
  };
  const frSel = $('fr-select');
  if (frSel) frSel.onchange = () => { state.filter.franchise = frSel.value; applyFilter(); updateFabBadge(); };

  $('filter-clear').onclick = () => {
    state.filter = { search: '', category: 'all', franchise: 'all', status: 'all', isNew: false };
    $('search').value = '';
    if (frSel) frSel.value = 'all';
    syncSearchUI();
    refreshChipActive();
    applyFilter();
  };

  // grid / list view toggle
  document.querySelectorAll('.view-toggle button').forEach(el => {
    el.onclick = () => {
      if (state.view === el.dataset.v) return;
      state.view = el.dataset.v;
      localStorage.setItem('view', state.view);
      document.querySelectorAll('.view-toggle button').forEach(b => b.classList.toggle('active', b.dataset.v === state.view));
      $('grid').classList.toggle('list', state.view === 'list');
      buildGrid();
    };
  });
}

// Build every card once. Filtering afterwards only toggles visibility, so the
// 100+ <img> elements are never recreated/re-decoded — that's what was janky.
// Images are mounted when they come near the viewport and UNMOUNTED when they
// leave it. loading="lazy" only defers the first load: once an image has been
// seen it stays decoded for as long as it is in the DOM, and a decoded frame
// costs width*height*4 bytes. Scrolling the 2,066-card collection to the
// bottom would accumulate about 1.4 GB, which a phone's renderer does not have.
//
// 900px of margin on each side: far enough that an image is ready before it is
// visible, close enough that the live set stays in the dozens.
let imgObserver = null;

function mountImages(root) {
  if (imgObserver) imgObserver.disconnect();
  if (!('IntersectionObserver' in window)) {
    // No observer: load everything, as before. Better a heavy page than none.
    root.querySelectorAll('img[data-src]').forEach(i => { i.src = i.dataset.src; });
    return;
  }
  imgObserver = new IntersectionObserver(entries => {
    for (const e of entries) {
      const img = e.target;
      if (e.isIntersecting) {
        if (!img.getAttribute('src')) {
          img.onerror = () => {
            img.style.display = 'none';
            if (img.parentElement) img.parentElement.classList.add('noimg');
          };
          img.src = img.dataset.src;
        }
      } else if (img.getAttribute('src')) {
        // removeAttribute rather than src='': an empty src re-requests the
        // page itself in some browsers and fires an error.
        img.removeAttribute('src');
      }
    }
  }, { rootMargin: '900px 0px' });
  root.querySelectorAll('img[data-src]').forEach(i => imgObserver.observe(i));
}

function buildGrid() {
  const today = new Date().toISOString().slice(0, 10);
  const type = state.col.type;
  const grid = $('grid');
  const render = state.view === 'list' ? rowHTML : cardHTML;
  grid.innerHTML = state.items.map(m => render(m, type, today)).join('');
  // One delegated listener instead of 2,066 closures.
  grid.onclick = e => {
    const el = e.target.closest('.item');
    if (el && grid.contains(el)) openView(el.dataset.id);
  };
  applyFilter();
  mountImages(grid);
}

// Show/hide existing cards according to the current filter — no DOM rebuild.
function applyFilter() {
  const grid = $('grid');
  if (!grid) return;
  const q = state.filter.search.trim().toLowerCase();
  const cat = state.filter.category, st = state.filter.status, fr = state.filter.franchise;
  let visible = 0;
  grid.querySelectorAll('.item').forEach(el => {
    const show =
      (cat === 'all' || el.dataset.cat === cat) &&
      (st === 'all' || el.dataset.status === st) &&
      (fr === 'all' || el.dataset.fr === fr) &&
      (!state.filter.isNew || el.dataset.new === '1') &&
      (!q || (el.dataset.search || '').includes(q));
    el.style.display = show ? '' : 'none';
    if (show) visible++;
  });
  const empty = $('empty');
  if (empty) empty.hidden = visible > 0;

  // Say what the filters are doing. Highlighted chips are the only signal
  // otherwise, and with five axes that is easy to lose track of.
  const sum = $('filter-summary');
  if (sum) {
    const total = grid.querySelectorAll('.item').length;
    const on = visible !== total;
    sum.hidden = !on;
    if (on) $('filter-count').textContent = `${visible} / ${total} 件`;
  }
}

// Rebuild a single card in place (after its status changed) — one image, cheap.
function refreshCard(m) {
  const grid = $('grid');
  if (!grid || !state.col) return;
  const el = grid.querySelector(`.item[data-id="${m.id}"]`);
  if (!el) return;
  const render = state.view === 'list' ? rowHTML : cardHTML;
  const tmp = document.createElement('template');
  tmp.innerHTML = render(m, state.col.type, new Date().toISOString().slice(0, 10)).trim();
  const fresh = tmp.content.firstElementChild;
  el.replaceWith(fresh);
  // The click is delegated on the grid, but the new image is not observed by
  // anyone yet — without this the rebuilt card never loads its photo.
  if (imgObserver) fresh.querySelectorAll('img[data-src]').forEach(i => imgObserver.observe(i));
  else fresh.querySelectorAll('img[data-src]').forEach(i => { i.src = i.dataset.src; });
}

// Update the status chips and the collection's header without rebuilding the
// toolbar.
function refreshStatusUI() {
  const counts = statusCounts();
  document.querySelectorAll('#status-chips .pill').forEach(el => {
    const c = el.querySelector('.count');
    if (c) c.textContent = counts[el.dataset.status] ?? 0;
  });
  const head = document.querySelector('.col-head');
  if (!head || !state.user) return;
  const owned = counts.sealed + counts.wip + counts.done;
  for (const [cls, n] of [['own', owned], ['way', counts.ordered], ['want', counts.wishlist]])
    head.querySelector(`.hs.${cls} .hs-n`).textContent = n;
  const pct = counts.all ? 100 * owned / counts.all : 0;
  head.querySelector('.hero-progress').outerHTML = ownedBarHTML(pct);
}

// Reflect the active filter on the chips without rebuilding the page.
function refreshChipActive() {
  document.querySelectorAll('#cat-chips .pill').forEach(el =>
    el.classList.toggle('active', el.dataset.cat === state.filter.category));
  document.querySelectorAll('#status-chips .pill').forEach(el =>
    el.classList.toggle('active', el.dataset.status === state.filter.status));
  $('new-only').classList.toggle('active', state.filter.isNew);
  updateFabBadge();
}

// shared card markup (used by collection grid + "my collection" page)
// Grid cells are ~170px on a phone and the catalogue's own covers run to
// 1500x1500. A decoded frame costs width*height*4 bytes whatever it is drawn
// at, so a 2,000-card grid of originals decodes gigabytes — which pins the
// main thread and leaves the page scrolling (that runs on the compositor)
// while taps go unanswered. Every small rendition goes through here; the
// detail view's main photo keeps the original.
function thumbURL(u) {
  if (!u || !u.startsWith('/photos/') || u.startsWith('/photos/thumb/')) return u;
  const q = u.indexOf('?');
  return q < 0
    ? '/photos/thumb/' + u.slice(8)
    : '/photos/thumb/' + u.slice(8, q) + u.slice(q);
}

function cardHTML(m, type, today) {
  const rd = m.releaseDate || '';
  const upcoming = rd && rd > today;
  const search = `${m.name} ${m.nameZh} ${m.notes}`.toLowerCase();
  return `
    <div class="item card" data-id="${escapeAttr(m.id)}" data-cat="${escapeAttr(m.category || '')}" data-status="${escapeAttr(m.status)}" data-fr="${escapeAttr(m.franchise || '')}"${m.isNew ? ' data-new="1"' : ''} data-search="${escapeAttr(search)}">
      <div class="photo${m.photoUrl ? '' : ' noimg'}">
        ${m.photoUrl ? `<img data-src="${escapeAttr(thumbURL(m.photoUrl))}" decoding="async" alt="">` : ''}
        ${m.status !== 'none' ? `<span class="status-chip s-${m.status}">${statusLabel(m.status, type)}</span>` : ''}
        ${upcoming ? '<span class="soon-chip">未发售</span>' : ''}
        ${m.isNew ? '<span class="new-chip">新商品</span>' : ''}
        ${m.myPhotos ? `<span class="mine-chip" title="我的照片 ${m.myPhotos} 张">📷 ${m.myPhotos}</span>` : ''}
      </div>
      <div class="band">${bandHTML(m)}</div>
      <div class="card-body">
        <div class="name">${escapeHtml(m.name || m.nameZh || '(未命名)')}</div>
        ${m.nameZh && m.name ? `<div class="name-zh">${escapeHtml(m.nameZh)}</div>` : ''}
        <div class="card-foot">
          <span class="rel">${escapeHtml(rd)}</span><b class="yen">${fmtPrice(m.price)}</b>
        </div>
      </div>
    </div>`;
}

// compact list-row markup (used when the collection page is in list view)
function rowHTML(m, type, today) {
  const rd = m.releaseDate || '';
  const upcoming = rd && rd > today;
  const search = `${m.name} ${m.nameZh} ${m.notes}`.toLowerCase();
  return `
    <div class="item row-item" data-id="${escapeAttr(m.id)}" data-cat="${escapeAttr(m.category || '')}" data-status="${escapeAttr(m.status)}" data-fr="${escapeAttr(m.franchise || '')}"${m.isNew ? ' data-new="1"' : ''} data-search="${escapeAttr(search)}">
      <div class="ri-photo${m.photoUrl ? '' : ' noimg'}">${m.photoUrl ? `<img data-src="${escapeAttr(thumbURL(m.photoUrl))}" decoding="async" alt="">` : ''}</div>
      <div class="ri-main">
        <div class="ri-name">${escapeHtml(m.name || m.nameZh || '(未命名)')}</div>
        <div class="ri-sub"><span class="ri-grade">${bandHTML(m)}</span>${rd ? `<span class="${upcoming ? 'upcoming' : ''}">${escapeHtml(rd)}${upcoming ? ' · 未发售' : ''}</span>` : ''}${m.isNew ? '<span class="badge new">新商品</span>' : ''}</div>
      </div>
      ${m.status !== 'none' ? `<span class="badge s-${m.status}">${statusLabel(m.status, type)}</span>` : state.user ? '<span class="badge s-none">未拥有</span>' : ''}
      <div class="ri-price">${fmtPrice(m.price) || ''}</div>
    </div>`;
}

// ---------- view (detail) modal ----------
function openView(id) {
  const m = state.items.find(x => x.id === id);
  if (!m) return;
  state.viewingId = id;
  const col = byCode(m.series) || state.col || {};
  const type = col.type || 'kit';
  const today = new Date().toISOString().slice(0, 10);

  showPhoto(m.photoUrl);
  // The list payload only carries the cover. Show it at once, then fetch the
  // rest so opening a card never waits on a request.
  $('v-thumbs').hidden = true;
  loadGallery(id, m.photoUrl);
  $('view-card').style.setProperty('--accent', col.color);
  $('v-band').innerHTML = `${bandHTML(m)}<i>${escapeHtml(col.code || m.series)}</i>`;
  $('v-new').hidden = !m.isNew;
  $('v-name').textContent = m.name || m.nameZh || '(未命名)';
  const zh = $('v-namezh');
  if (m.nameZh && m.name) { zh.textContent = m.nameZh; zh.hidden = false; } else zh.hidden = true;

  const facts = [];
  if (m.releaseDate) facts.push(['发售日', m.releaseDate, m.releaseDate > today]);
  const fp = fmtPrice(m.price);
  if (fp) facts.push(['定价', fp, false]);
  $('v-facts').innerHTML = facts.map(([k, v, up]) =>
    `<div class="fact"><dt>${k}</dt><dd class="${up ? 'upcoming' : ''}">${escapeHtml(v)}${up ? ' · 未发售' : ''}</dd></div>`).join('');

  const url = officialUrl(m);
  const a = $('v-official');
  if (url) { a.href = url; a.hidden = false; } else a.hidden = true;

  for (const el of ['v-status-wrap', 'v-myphotos', 'v-actions']) $(el).hidden = !state.user;
  if (state.user) renderViewStatus(m, type);

  const nw = $('v-notes-wrap');
  if (m.notes) { $('v-notes').textContent = m.notes; nw.hidden = false; } else nw.hidden = true;

  $('view-bg').hidden = false;
}

// ---------- 详情页图库 ----------
let galleryShots = [];
let myPhotos = [];

async function loadGallery(id, cover) {
  let shots = [];
  try {
    const it = await api.item(id);
    shots = it.photos || [];
    myPhotos = it.userPhotos || [];
  } catch { return; }
  if (state.viewingId !== id) return;   // user moved on while we fetched

  // The owner's own photos lead: a built model is what you actually came to
  // look at, and the official shots are one tap away.
  const mine = myPhotos.map(p => p.url);

  // The cover and the gallery's first shot are the same photograph from two
  // places: the cover comes off the listing card, the gallery off the detail
  // page. Sometimes byte-identical, sometimes the same picture at 450px vs
  // 1500px — either way showing both put two near-identical images at the
  // front. When a gallery exists it supersedes the cover, and it carries the
  // larger versions.
  //
  // A cover the OWNER set is different: it isn't in the gallery, so it must
  // still appear. Everything this app scraped is named after the item —
  // "<id>.<ext>" or "<id>_<n>.<ext>"; uploads are "upload-<date>-<id>.<ext>".
  const bare = u => (u || '').split('?')[0].split('/').pop();
  const file = bare(cover);
  const ownCover = !!cover && !file.startsWith(id + '.') && !file.startsWith(id + '_');
  const official = shots.length ? shots.slice() : (cover ? [cover] : []);
  if (ownCover && !official.some(u => bare(u) === file) && !mine.some(u => bare(u) === file)) {
    official.unshift(cover);
  }
  galleryShots = mine.concat(official);

  renderMyPhotos(id);

  const strip = $('v-thumbs');
  if (galleryShots.length < 2) {
    // Clear as well as hide: leaving the previous item's markup in place is
    // one CSS rule away from showing it.
    strip.innerHTML = '';
    strip.hidden = true;
    return;
  }
  strip.innerHTML = galleryShots.map((u, i) =>
    `<button class="vthumb${i === 0 ? ' active' : ''}${i < mine.length ? ' vmine' : ''}" data-i="${i}" aria-label="第 ${i + 1} 张">
       <img src="${escapeAttr(thumbURL(u))}" loading="lazy" decoding="async" alt=""></button>`).join('');
  strip.hidden = false;
  strip.querySelectorAll('.vthumb').forEach(b => {
    b.onclick = () => showShot(+b.dataset.i);
  });
  if (galleryShots[0] !== cover) showShot(0);
}

// ---------- 我的照片 ----------
function renderMyPhotos(id) {
  const box = $('v-myphotos');
  if (!state.user) { box.innerHTML = ''; return; }
  box.innerHTML = `
    <div class="view-section-label">我的照片 <span class="mp-count">${myPhotos.length}</span></div>
    <div class="mp-list">
      ${myPhotos.map(p => `
        <div class="mp-item" data-pid="${p.id}">
          <img src="${escapeAttr(thumbURL(p.url))}" loading="lazy" decoding="async" alt="">
          <button class="mp-del" data-pid="${p.id}" aria-label="删除">×</button>
        </div>`).join('')}
      <button class="mp-add" id="mp-add" aria-label="添加照片">＋</button>
    </div>
    <input type="file" id="mp-file" accept="image/*" multiple hidden>
    <div class="mp-state" id="mp-state"></div>`;

  const file = $('mp-file');
  $('mp-add').onclick = () => file.click();
  file.onchange = async () => {
    const st = $('mp-state');
    const files = [...file.files];
    file.value = '';
    for (let i = 0; i < files.length; i++) {
      st.textContent = files.length > 1 ? `上传中 ${i + 1}/${files.length}…` : '上传中…';
      try {
        const up = await api.upload(files[i]);
        const p = await api.addUserPhoto(id, up.url, '');
        myPhotos.push(p);
      } catch (e) {
        st.textContent = '失败: ' + e.message;
        return;
      }
    }
    st.textContent = '';
    if (state.viewingId === id) loadGallery(id, currentCover(id));
  };
  box.querySelectorAll('.mp-del').forEach(b => {
    b.onclick = async (e) => {
      e.stopPropagation();
      if (!confirm('确认删除此照片？')) return;
      try {
        await api.delUserPhoto(id, b.dataset.pid);
        myPhotos = myPhotos.filter(p => String(p.id) !== String(b.dataset.pid));
        if (state.viewingId === id) loadGallery(id, currentCover(id));
      } catch (e2) { $('mp-state').textContent = '失败: ' + e2.message; }
    };
  });
  box.querySelectorAll('.mp-item img').forEach((im, i) => {
    im.onclick = () => showShot(i);
  });
}

function currentCover(id) {
  const m = state.items.find(x => x.id === id);
  return m ? m.photoUrl : '';
}

// The small copy first, since the page behind has usually loaded it already,
// and the full picture over it when that arrives.
function showPhoto(url) {
  const vp = $('v-photo');
  const none = () => {
    vp.className = 'view-photo noimg';
    vp.innerHTML = '<span>暂无官方图片</span>';
  };
  if (!url) { none(); return; }
  const small = new Image(), full = new Image();
  const failed = e => { e.target.remove(); if (!vp.childElementCount) none(); };
  small.onerror = full.onerror = failed;
  full.onload = () => small.remove();   // it would show through a transparent picture
  small.alt = full.alt = '';
  vp.className = 'view-photo';
  vp.replaceChildren(small, full);
  small.src = thumbURL(url);
  full.src = url;
}

function showShot(i) {
  if (i < 0 || i >= galleryShots.length) return;
  showPhoto(galleryShots[i]);
  $('v-thumbs').querySelectorAll('.vthumb').forEach(b =>
    b.classList.toggle('active', +b.dataset.i === i));
}

function currentShot() {
  const a = $('v-thumbs').querySelector('.vthumb.active');
  return a ? +a.dataset.i : 0;
}

function renderViewStatus(m, type) {
  const sets = statusSet(type).filter(s => s.key !== 'all');
  $('v-status').innerHTML = sets.map(s =>
    `<span class="pill ${m.status === s.key ? 'active' : ''}" data-k="${s.key}">${s.label}</span>`).join('');
  $('v-status').querySelectorAll('.pill').forEach(el => {
    el.onclick = async () => {
      if (m.status === el.dataset.k) return;
      const prev = m.status;
      m.status = el.dataset.k;
      renderViewStatus(m, type);
      try {
        await api.saveItem(m.id, { status: m.status });
        // Incrementally update the page behind the modal instead of a full rebuild.
        if (state.col && currentRoute().name === 'collection' && state.col.code === m.series) {
          refreshCard(m);
          refreshStatusUI();
          applyFilter();
          api.stats().then(s => { state.stats = s; renderNav(); }).catch(() => {});
        } else {
          await render();                        // mine / landing — full refresh (rare, few cards)
        }
      } catch (e) {
        m.status = prev; renderViewStatus(m, type);
        alert('状态保存失败: ' + e.message);
      }
    };
  });
}

function closeView() { $('view-bg').hidden = true; state.viewingId = null; }

function showSave(text, color) {
  const el = $('save-state');
  if (!el) return;
  el.textContent = text; el.style.color = color || '';
  if (text.startsWith('已保存')) {
    setTimeout(() => { if (el.textContent === text) { el.textContent = ''; el.style.color = ''; } }, 2000);
  }
}

// ---------- modal ----------
const colType = code => { const c = byCode(code); return c ? c.type : 'kit'; };

// Build the official product page URL from the item's id + its collection's source.
function officialUrl(item) {
  const c = byCode(item.series);
  if (!c || !item.id) return '';
  if (c.scraper === 'bandai-hobby' && /^01_\d+$/.test(item.id))
    return `https://bandai-hobby.net/item/${item.id}/`;
  // Premium Bandai exclusives are sold on the PB store, not the hobby site.
  if (c.scraper === 'bandai-hobby' && /^pb-\d+$/.test(item.id))
    return `https://p-bandai.jp/item/item-${item.id.slice(3)}/`;
  if (c.scraper === 'tamashii' && /^tw-\d+$/.test(item.id))
    return `https://tamashiiweb.com/item/${item.id.slice(3)}/`;
  return '';
}

function fillStatusSelect(type, selected) {
  const keys = statusSet(type).filter(s => s.key !== 'all').map(s => s.key);
  if (!keys.includes(selected)) selected = 'none';
  $('f-status').innerHTML = keys.map(k => `<option value="${k}" ${k === selected ? 'selected' : ''}>${statusLabel(k, type)}</option>`).join('');
}
function openEdit(id) {
  const m = state.items.find(x => x.id === id);
  if (!m) return;
  state.editingId = id;
  $('modal-title').textContent = '编辑';
  fillForm(m);
  $('modal-delete').hidden = !state.admin;   // removes it from everyone's catalogue
  $('modal-bg').hidden = false;
}
function fillForm(m) {
  $('f-name').value = m.name || '';
  $('f-nameZh').value = m.nameZh || '';
  $('f-series').value = m.series;
  fillStatusSelect(colType(m.series), m.status || 'none');
  const url = officialUrl(m);
  const link = $('f-official');
  if (url) { link.href = url; link.hidden = false; } else link.hidden = true;
  $('f-category').value = m.category || '';
  $('f-release').value = m.releaseDate || '';
  $('f-price').value = m.price || '';
  $('f-photo').value = m.photoUrl || '';
  $('f-notes').value = m.notes || '';
  updatePhotoPreview();
}
function closeModal() { $('modal-bg').hidden = true; state.editingId = null; }
async function saveModal() {
  showSave('保存中…');
  try {
    await api.saveItem(state.editingId, {
      status: $('f-status').value,
      nameZh: $('f-nameZh').value.trim(),
      notes: $('f-notes').value.trim(),
      photoUrl: $('f-photo').value.trim(),
    });
  } catch (e) { alert('保存失败: ' + e.message); return; }
  closeModal();
  await render();
  showSave('已保存 ✓', 'var(--t-done)');
}
async function deleteModal() {
  if (!state.editingId) return;
  if (!confirm('确认删除此商品？')) return;
  try { await api.deleteItem(state.editingId); }
  catch (e) { alert(e.message); return; }
  closeModal();
  await render();
}
function updatePhotoPreview() {
  const url = $('f-photo').value.trim();
  const img = $('f-photo-preview');
  if (url) { img.src = url; img.classList.add('show'); } else img.classList.remove('show');
}

$('modal-cancel').onclick = closeModal;
$('modal-save').onclick = saveModal;
$('modal-delete').onclick = deleteModal;
$('f-photo').oninput = updatePhotoPreview;
$('f-photo-clear').onclick = () => { $('f-photo').value = ''; updatePhotoPreview(); };
$('f-photo-drop').onclick = () => $('f-photo-file').click();
$('f-photo-drop').addEventListener('dragover', e => { e.preventDefault(); $('f-photo-drop').classList.add('dragover'); });
$('f-photo-drop').addEventListener('dragleave', () => $('f-photo-drop').classList.remove('dragover'));
$('f-photo-drop').addEventListener('drop', e => {
  e.preventDefault(); $('f-photo-drop').classList.remove('dragover');
  const f = e.dataTransfer.files[0];
  if (f && f.type.startsWith('image/')) uploadPhoto(f);
});
$('f-photo-file').onchange = e => { if (e.target.files[0]) uploadPhoto(e.target.files[0]); e.target.value = ''; };
async function uploadPhoto(file) {
  const drop = $('f-photo-drop');
  drop.textContent = '上传中…';
  try {
    const r = await api.upload(file);
    $('f-photo').value = r.url; updatePhotoPreview();
    drop.textContent = '已上传 ✓';
    setTimeout(() => drop.textContent = '拖拽图片到此 / 点击上传', 1500);
  } catch (e) { drop.textContent = '上传失败: ' + e.message; }
}
$('modal-bg').onclick = e => { if (e.target === $('modal-bg')) closeModal(); };

// view modal wiring
$('view-close').onclick = closeView;
$('view-edit').onclick = () => { const id = state.viewingId; closeView(); openEdit(id); };
$('view-bg').onclick = e => { if (e.target === $('view-bg')) closeView(); };

document.addEventListener('keydown', e => {
  if (e.key === 'Escape') {
    if (!$('modal-bg').hidden) closeModal();
    else if (!$('view-bg').hidden) closeView();
  }
  // Arrow keys page through the gallery while the detail view is open.
  if (!$('view-bg').hidden && galleryShots.length > 1) {
    if (e.key === 'ArrowLeft') { e.preventDefault(); showShot(currentShot() - 1); }
    if (e.key === 'ArrowRight') { e.preventDefault(); showShot(currentShot() + 1); }
  }
  if (e.key === '/' && document.activeElement && document.activeElement.tagName !== 'INPUT' && document.activeElement.tagName !== 'TEXTAREA') {
    const s = $('search'); if (s) { e.preventDefault(); s.focus(); }
  }
});

function escapeHtml(s) { return String(s ?? '').replace(/[&<>"']/g, c => ({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c])); }
function escapeAttr(s) { return escapeHtml(s); }

if ('serviceWorker' in navigator) {
  window.addEventListener('load', () => navigator.serviceWorker.register('/sw.js').catch(() => {}));
}

render().catch(failed);
