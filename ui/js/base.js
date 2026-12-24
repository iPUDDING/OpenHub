'use strict';
// Utilidades, conexión con el programa y estado. Los archivos de js/ comparten un mismo espacio de nombres y se cargan en el orden de index.html.

/* ================================================================ utilidades */

const $ = (sel, root = document) => root.querySelector(sel);

function el(tag, props, ...kids) {
  const node = document.createElement(tag);
  if (props) {
    for (const [k, v] of Object.entries(props)) {
      if (v === null || v === undefined || v === false) continue;
      if (k === 'class') node.className = v;
      else if (k === 'dataset') Object.assign(node.dataset, v);
      else if (k.startsWith('on') && typeof v === 'function') node.addEventListener(k.slice(2), v);
      else node.setAttribute(k, v === true ? '' : String(v));
    }
  }
  for (const kid of kids.flat(Infinity)) {
    if (kid === null || kid === undefined || kid === false) continue;
    node.append(kid.nodeType ? kid : document.createTextNode(String(kid)));
  }
  return node;
}

// Sólo se usa con los dibujos fijos de abajo (nunca con texto que venga de afuera).
function svg(markup) {
  const t = document.createElement('template');
  t.innerHTML = markup.trim();
  return t.content.firstChild;
}

const ICON = {
  home: '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M12 3 2.5 11.5H5V21h5.5v-6h3v6H19v-9.5h2.5z" fill="currentColor"/></svg>',
  search: '<svg viewBox="0 0 24 24" aria-hidden="true"><circle cx="10.5" cy="10.5" r="6.3" fill="none" stroke="currentColor" stroke-width="2.4"/><path d="m15.4 15.4 5 5" fill="none" stroke="currentColor" stroke-width="2.8" stroke-linecap="round"/></svg>',
  box: '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M4 7.5 12 3l8 4.5v9L12 21l-8-4.5z" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linejoin="round"/><path d="M4 7.5 12 12l8-4.5M12 12v9" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linejoin="round"/></svg>',
  refresh: '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M19.5 10.5A7.7 7.7 0 0 0 6 6.6L4.5 8.2M4.5 4v4.2h4.2M4.5 13.5A7.7 7.7 0 0 0 18 17.4l1.5-1.6M19.5 20v-4.2h-4.2" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round"/></svg>',
  gear: '<svg viewBox="0 0 24 24" aria-hidden="true"><circle cx="12" cy="12" r="5.6" fill="none" stroke="currentColor" stroke-width="2.4"/><circle cx="12" cy="12" r="2" fill="currentColor"/><path d="M12 2.6v3.2M12 18.2v3.2M2.6 12h3.2M18.2 12h3.2M5.4 5.4l2.2 2.2M16.4 16.4l2.2 2.2M5.4 18.6l2.2-2.2M16.4 7.6l2.2-2.2" fill="none" stroke="currentColor" stroke-width="2.6" stroke-linecap="round"/></svg>',
  info: '<svg viewBox="0 0 24 24" aria-hidden="true"><circle cx="12" cy="12" r="9" fill="none" stroke="currentColor" stroke-width="2.2"/><path d="M12 11v6" fill="none" stroke="currentColor" stroke-width="2.6" stroke-linecap="round"/><circle cx="12" cy="7.5" r="1.5" fill="currentColor"/></svg>',
  star: '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M12 2.8l2.8 5.9 6.4.8-4.7 4.4 1.2 6.4L12 17.2l-5.7 3.1 1.2-6.4-4.7-4.4 6.4-.8z" fill="#F5B82E" stroke="#8A5A00" stroke-width="1" stroke-linejoin="round"/></svg>',
  download: '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M12 4v11M7 10.5l5 5 5-5M5 19.5h14" fill="none" stroke="currentColor" stroke-width="2.4" stroke-linecap="round" stroke-linejoin="round"/></svg>',
  arrow: '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M4 12h15M13 6l6 6-6 6" fill="none" stroke="currentColor" stroke-width="2.4" stroke-linecap="round" stroke-linejoin="round"/></svg>',
  x: '<svg viewBox="0 0 20 20" aria-hidden="true"><path d="M5 5l10 10M15 5L5 15" fill="none" stroke="currentColor" stroke-width="2.4" stroke-linecap="square"/></svg>',
  check: '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M5 12.5l4.5 4.5L19 7.5" fill="none" stroke="currentColor" stroke-width="3" stroke-linecap="round" stroke-linejoin="round"/></svg>',
  shield: '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M12 3l7 3v5.5c0 4.4-3 7.7-7 9.5-4-1.8-7-5.1-7-9.5V6z" fill="none" stroke="#8E7CFF" stroke-width="2" stroke-linejoin="round"/><path d="M8.8 12.2l2.4 2.4 4.2-4.6" fill="none" stroke="#2ECC71" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round"/></svg>',
};
const ic = (name) => svg(ICON[name]);

const CAT_ICON = {
  'Productividad': 'cat-prod', 'Entretenimiento': 'cat-ent', 'Herramientas': 'cat-tools',
  'Educación': 'cat-edu', 'Juegos': 'cat-games', 'Diseño y Arte': 'cat-art', 'IA y Chat': 'cat-ai',
};

const nf1 = new Intl.NumberFormat('es-AR', { minimumFractionDigits: 1, maximumFractionDigits: 1 });
function fmtSize(n) {
  if (n >= 1073741824) return nf1.format(n / 1073741824) + ' GB';
  if (n >= 1048576) return nf1.format(n / 1048576) + ' MB';
  if (n >= 1024) return nf1.format(n / 1024) + ' KB';
  return n + ' B';
}
function fmtEta(sec) {
  if (!isFinite(sec) || sec < 0) return '';
  if (sec < 5) return 'ya casi';
  if (sec < 60) return 'faltan unos ' + Math.round(sec / 5) * 5 + ' s';
  const m = Math.round(sec / 60);
  return m < 60 ? 'faltan unos ' + m + ' min' : 'faltan más de una hora';
}
const pct = (p) => (p.total > 0 ? Math.min(100, Math.floor((p.received * 100) / p.total)) : 0);
const osName = (o) => ({ windows: 'Windows', linux: 'Linux', any: 'Cualquier sistema' }[o] || o);
const kindName = (k) => ({ installer: 'Instalador', program: 'Archivo .exe', archive: 'Paquete', source: 'Código fuente' }[k] || k);

/* ================================================================ conexión con el programa */

let token = '';
try {
  const m = /[#&]t=([0-9a-f]+)/.exec(location.hash);
  if (m) {
    token = m[1];
    sessionStorage.setItem('openhub-token', token);
    history.replaceState(null, '', location.pathname);
  } else {
    token = sessionStorage.getItem('openhub-token') || '';
  }
} catch (_) { /* sin almacenamiento: se sigue con lo que haya */ }

async function api(path, body) {
  const opt = { method: body === undefined ? 'GET' : 'POST', headers: { 'X-OpenHub-Token': token } };
  if (body !== undefined) {
    opt.headers['Content-Type'] = 'application/json';
    opt.body = JSON.stringify(body);
  }
  const res = await fetch(path, opt);
  let data = null;
  try { data = await res.json(); } catch (_) { /* sin cuerpo */ }
  if (!res.ok) {
    const e = new Error((data && data.error) || 'Error ' + res.status);
    e.status = res.status;
    throw e;
  }
  return data;
}

/* ================================================================ estado de la interfaz */

const S = { d: null, view: 'home', q: '', cat: '', dlg: null, sig: '', built: false, fails: 0, dead: false, seq: 0, applied: 0, banner: '', confirm: '', openNews: new Set(), zoom: -1, hubSig: '' };

function primary(app) {
  const plat = S.d.platform;
  return app.downloads.find((d) => d.primary && d.os === plat)
    || app.downloads.find((d) => d.primary && d.os === 'any')
    || app.downloads.find((d) => d.primary) || app.downloads[0];
}
function osChips(app) {
  const set = [];
  for (const o of ['windows', 'linux']) if (app.downloads.some((d) => d.os === o)) set.push(o);
  return set;
}
const hasFile = (p) => p.phase === 'done';
const isBusy = (p) => p.phase === 'downloading' || p.phase === 'joining' || p.phase === 'verifying';

function iconSrc(app) { return app.iconData || ('assets/' + app.icon); }

function signature(d) {
  const rm = d.remote || {};
  const parts = [d.online, d.downloadDir, d.platform, d.user, [rm.enabled, rm.ok, rm.seq, rm.source, rm.error].join(',')];
  for (const a of d.apps) for (const dl of a.downloads) {
    const p = dl.progress;
    parts.push([a.id, a.name, a.version, a.iconData ? a.iconData.length : '', (a.changes || []).join('~'), a.new ? 'n' : '', (a.shots || []).map((s) => s.id.slice(0, 8)).join(','), (a.withdrawn || []).join(','), dl.id, dl.size, p.phase, p.verified || '', p.error || '', p.part || '', p.version || '', p.update ? 'u' + (p.oldVersion || '') : '', p.replaced ? 'r' + (p.replaced.deleted ? 'd' : '') : ''].join(':'));
  }
  return parts.join('|');
}

let toastTimer = 0;
function toast(msg, bad) {
  const box = $('#toast');
  if (!box) return;
  box.replaceChildren(el('div', { class: 'toast' + (bad ? ' bad' : ''), role: bad ? 'alert' : 'status' }, msg));
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => box.replaceChildren(), bad ? 9000 : 6000);
}
