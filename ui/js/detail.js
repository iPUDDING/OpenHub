'use strict';
// La ventana con el detalle de una app.

/* ================================================================ detalle de una app */

// Capturas de pantalla: miniaturas, y una grande al tocarlas.
function gallery(app) {
  const shots = app.shots || [];
  if (!shots.length) return null;
  const show = (i) => { S.zoom = i; renderDialog(); };
  const n = shots.length;
  const img = (s, i) => el('img', {
    src: '/shot/' + s.id, alt: 'Captura ' + (i + 1) + ' de ' + app.name, width: s.width, height: s.height,
    onerror: (e) => { e.target.replaceWith(el('span', { class: 'shot-off' }, 'No pude cargar la captura')); },
  });
  if (S.zoom >= 0 && S.zoom < n) {
    return el('div', { class: 'zoom' }, img(shots[S.zoom], S.zoom),
      el('div', { class: 'btnrow' },
        n > 1 ? btn('Anterior', 'ghost', () => show((S.zoom + n - 1) % n)) : null,
        n > 1 ? el('span', { class: 'hint' }, (S.zoom + 1) + ' de ' + n) : null,
        n > 1 ? btn('Siguiente', 'ghost', () => show((S.zoom + 1) % n)) : null,
        btn('Achicar', 'purple', () => show(-1))));
  }
  return el('ul', { class: 'shots', 'aria-label': 'Capturas de pantalla' }, shots.map((s, i) => el('li', null,
    el('button', { type: 'button', 'aria-label': 'Agrandar la captura ' + (i + 1), onclick: () => show(i) }, img(s, i)))));
}

function dialogContent(app) {
  const d = S.d;
  const rows = app.downloads.map((dl) => {
    const p = dl.progress;
    const meta = [osName(dl.os), kindName(dl.kind), fmtSize(dl.size)];
    if (dl.parts > 1) meta.push('se baja en ' + dl.parts + ' partes y OpenHub las une');
    return el('li', { class: 'dl' },
      el('div', { class: 'dl-top' }, el('b', null, dl.label), el('ul', { class: 'chips' }, meta.map((m) => el('li', null, m)))),
      dl.sha256 ? el('p', { class: 'sha' }, 'SHA-256 publicada por el autor: ' + dl.sha256) : null,
      hasFile(p) && p.sha256 ? el('p', { class: 'sha' }, 'SHA-256 calculada por OpenHub: ' + p.sha256) : null,
      actionArea(app, dl));
  });
  const sub = [app.category, app.version ? 'versión ' + app.version : null].filter(Boolean).join(' · ');
  return el('div', { class: 'dlg' },
    el('div', { class: 'dlg-head' },
      el('img', { src: iconSrc(app), alt: '' }),
      el('div', { class: 't' }, el('h2', { id: 'dlg-title' }, app.name), el('p', { class: 'sub' }, sub)),
      el('button', { type: 'button', class: 'dlg-x', 'aria-label': 'Cerrar', onclick: () => $('#dlg').close() }, ic('x'))),
    el('div', { class: 'dlg-body' },
      el('p', { class: 'lead' }, app.description),
      gallery(app),
      app.details.length ? el('ul', { class: 'dots' }, app.details.map((t) => el('li', null, t))) : null,
      app.changes && app.changes.length ? el('div', { class: 'news' }, el('h3', null, 'Novedades' + (app.version ? ' de la versión ' + app.version : '')), el('ul', { class: 'dots' }, app.changes.map((t) => el('li', null, t)))) : null,
      el('ul', { class: 'list' }, rows),
      el('p', { class: 'hint' }, 'Se guarda en: ' + d.downloadDir + (d.platform === 'windows' ? '\\' : '/') + (app.folder || app.name)),
      app.admin ? el('p', { class: 'hint' }, 'Al abrirla, Windows te va a pedir permisos de administrador.') : null,
      el('p', { class: 'hint' }, 'Si Windows muestra «Windows protegió su PC», es porque el instalador no tiene firma digital. Mirá «Antes de instalar» en Acerca de.')));
}

function openDialog(id) {
  S.dlg = id;
  S.zoom = -1;
  renderDialog();
}

function renderDialog() {
  const dlg = $('#dlg');
  if (!dlg) return;
  const app = S.dlg && S.d.apps.find((a) => a.id === S.dlg);
  if (!app) {
    if (dlg.open) dlg.close();
    return;
  }
  const top = $('.dlg-body', dlg) ? $('.dlg-body', dlg).scrollTop : 0;
  dlg.setAttribute('aria-labelledby', 'dlg-title');
  dlg.replaceChildren(dialogContent(app));
  if (!dlg.open) dlg.showModal();
  else if ($('.dlg-body', dlg)) $('.dlg-body', dlg).scrollTop = top;
}
