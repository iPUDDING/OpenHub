'use strict';
// Estructura general, actualización de la pantalla y arranque (va último).

/* ================================================================ estructura general */

const NAV = [
  ['home', 'Inicio', 'home'], ['explore', 'Explorar', 'search'], ['mine', 'Mis Apps', 'box'],
  ['updates', 'Actualizaciones', 'refresh'], ['settings', 'Configuración', 'gear'], ['about', 'Acerca de', 'info'],
];
const VIEWS = { home: viewHome, explore: viewExplore, mine: viewMine, updates: viewUpdates, settings: viewSettings, about: viewAbout };

function go(view, opts) {
  S.confirm = '';
  S.view = view;
  if (opts && 'cat' in opts) { S.cat = opts.cat; S.q = ''; }
  if (view === 'explore' && !opts) { S.cat = ''; }
  renderNav();
  renderView();
  window.scrollTo(0, 0);
}

function renderNav() {
  const nav = $('#nav');
  const mine = S.d ? S.d.apps.filter((a) => a.downloads.some((dl) => hasFile(dl.progress))).length : 0;
  const upd = S.d ? S.d.apps.filter((a) => a.downloads.some((dl) => hasUpdate(dl.progress))).length : 0;
  nav.replaceChildren(...NAV.map(([id, label, icon]) => el('button', {
    type: 'button', 'aria-current': S.view === id ? 'page' : null, onclick: () => go(id),
  }, ic(icon), label,
  id === 'mine' && mine > 0 ? el('span', { class: 'count' }, mine) : null,
  id === 'updates' && upd > 0 ? el('span', { class: 'count upd', 'aria-label': upd + (upd === 1 ? ' actualización' : ' actualizaciones') }, upd) : null)));
}

function renderProfile() {
  const d = S.d;
  $('#profile').replaceChildren(
    el('span', { class: 'avatar' }, el('span', { class: 'face' }, el('img', { src: 'assets/avatar.svg', alt: '' })), el('span', { class: 'dot' + (d.online ? '' : ' off') })),
    el('span', { class: 'who' }, el('b', null, d.user), el('span', { class: d.online ? '' : 'off' }, d.online ? 'En línea' : 'Sin conexión')));
  $('#status').replaceChildren(el('span', { class: 'dot' + (d.online ? '' : ' off') }),
    d.online ? 'Conectado a internet' : 'Sin conexión a internet');
}

function renderView() {
  const view = $('#view');
  const ae = document.activeElement;
  const keep = ae && ae.id === 'q' ? [ae.selectionStart, ae.selectionEnd] : null;
  const keepDir = ae && ae.id === 'dir' ? [ae.value, ae.selectionStart, ae.selectionEnd] : null;
  view.replaceChildren(...[].concat(VIEWS[S.view]()).filter(Boolean));
  if (keep) {
    const q = $('#q');
    if (q) { q.focus(); q.setSelectionRange(keep[0], keep[1]); }
  }
  if (keepDir) {
    const dir = $('#dir');
    if (dir) { dir.value = keepDir[0]; dir.focus(); dir.setSelectionRange(keepDir[1], keepDir[2]); }
  }
}

function renderBanner(msg) {
  if (S.banner === msg) return;
  S.banner = msg;
  $('#banner').replaceChildren(...(msg ? [el('div', { class: 'banner', role: 'alert' }, msg)] : []));
}

// Aviso de versión nueva de OpenHub (la ofrece la lista firmada; se instala sólo si tocás el botón).
function renderHubUpdate() {
  const u = S.d.hubUpdate;
  const key = JSON.stringify(u || null);
  if (key === S.hubSig) return;
  S.hubSig = key;
  const box = $('#hubupd');
  if (!u) { box.replaceChildren(); return; }
  const start = async () => {
    try { await api('/api/selfupdate', {}); } catch (e) { toast(e.message, true); }
    await refresh().catch(() => {});
    schedule();
  };
  let body;
  if (u.phase === 'downloading') {
    body = [el('span', null, 'Bajando OpenHub ' + u.version + '… ' + pct({ received: u.received, total: u.size }) + '%')];
  } else if (u.phase === 'restarting') {
    body = [el('span', null, 'Listo. OpenHub se está reiniciando con la versión ' + u.version + ' y va a abrir una ventana nueva. Ésta la podés cerrar.')];
  } else {
    body = [el('span', null, u.phase === 'error' ? u.error : 'Hay una versión nueva de OpenHub: ' + u.version + '.'),
      btn((u.phase === 'error' ? 'Reintentar' : 'Actualizar OpenHub') + ' · ' + fmtSize(u.size), 'green', start, 'refresh')];
  }
  box.replaceChildren(el('div', { class: 'hubupd' + (u.phase === 'error' ? ' bad' : ''), role: 'status' }, body));
}

function buildShell() {
  $('#app').replaceChildren(
    el('div', { class: 'frame' },
      el('div', { id: 'banner' }),
      el('div', { id: 'hubupd' }),
      el('header', { class: 'topbar' },
        el('div', { class: 'brand' }, el('img', { class: 'logo', src: 'assets/logo.svg', alt: '' }), el('img', { class: 'word', src: 'assets/wordmark.svg', alt: 'OpenHub' })),
        el('div', { class: 'status-pill', id: 'status' })),
      el('div', { class: 'layout' },
        el('aside', { class: 'side' }, el('nav', { class: 'nav', id: 'nav', 'aria-label': 'Principal' }), el('div', { class: 'profile', id: 'profile' })),
        el('main', { class: 'main', id: 'view' }))),
    el('dialog', { id: 'dlg' }),
    el('div', { id: 'toast', 'aria-live': 'polite' }));
  const dlg = $('#dlg');
  dlg.addEventListener('close', () => { S.dlg = null; S.confirm = ''; });
  dlg.addEventListener('click', (e) => { if (e.target === dlg) dlg.close(); });
  S.built = true;
}

function updateProgress() {
  for (const box of document.querySelectorAll('[data-prog]')) {
    const [appId, dlId] = box.dataset.prog.split('/');
    const app = S.d.apps.find((a) => a.id === appId);
    const dl = app && app.downloads.find((x) => x.id === dlId);
    if (dl && isBusy(dl.progress)) setProgress(box, dl.progress);
  }
}

async function refresh() {
  const seq = ++S.seq;
  const d = await api('/api/state');
  if (seq < S.applied) return; // llegó una respuesta más nueva antes que ésta
  S.applied = seq;
  const prev = S.sig;
  S.d = d;
  S.sig = signature(d);
  S.fails = 0;
  if (!S.built) buildShell();
  renderBanner('');
  renderHubUpdate();
  // Al reiniciarse, el programa viejo se cierra: no hay que avisar «se perdió la conexión».
  if (d.hubUpdate && d.hubUpdate.phase === 'restarting') S.dead = true;
  if (S.sig !== prev) {
    renderNav();
    renderProfile();
    renderView();
    renderDialog();
  } else {
    updateProgress();
  }
}

let pollTimer = 0;
function schedule() {
  clearTimeout(pollTimer);
  if (S.dead) return;
  const fast = S.d && (S.d.busy > 0 || (S.d.hubUpdate && S.d.hubUpdate.phase === 'downloading'));
  pollTimer = setTimeout(loop, fast ? 1000 : 3000);
}

async function loop() {
  if (S.dead) return;
  try {
    await refresh();
  } catch (e) {
    if (e.status === 401) {
      S.dead = true;
      const msg = 'Esta ventana ya no es válida. Cerrala y abrí OpenHub de nuevo desde su ícono.';
      if (!S.built) document.body.replaceChildren(el('p', { style: 'padding:24px;font:16px sans-serif;color:#fff' }, msg));
      else renderBanner(msg);
      return;
    }
    S.fails++;
    if (!e.status) console.error('OpenHub:', e);
    if (S.fails >= 3 && S.built) renderBanner('Se perdió la conexión con OpenHub. Si cerraste el programa, cerrá esta ventana y abrilo de nuevo.');
  }
  schedule();
}

window.addEventListener('beforeunload', (e) => {
  if (S.d && S.d.busy > 0) { e.preventDefault(); e.returnValue = ''; }
});
window.addEventListener('pagehide', () => {
  try { navigator.sendBeacon('/api/bye', new Blob([JSON.stringify({ t: token })], { type: 'application/json' })); } catch (_) { /* nada */ }
});

loop();
