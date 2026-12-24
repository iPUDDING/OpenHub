'use strict';
// Botones, descargas y tarjetas de app.

/* ================================================================ piezas reutilizables */

function btn(label, kind, onclick, icon) {
  return el('button', { type: 'button', class: 'btn btn-' + kind, onclick }, icon ? ic(icon) : null, label);
}

async function act(path, app, dl, okMsg) {
  try {
    await api(path, { app: app.id, dl: dl.id });
    if (okMsg) toast(okMsg);
  } catch (e) {
    toast(e.message, true);
  }
  await refresh().catch(() => {});
  schedule();
}

async function openDl(app, dl) {
  const hint = dl.kind === 'installer'
    ? 'Abriendo el instalador… Si Windows muestra «Windows protegió su PC», tocá «Más información» y después «Ejecutar de todas formas».'
    : 'Abriendo ' + app.name + '…';
  await act('/api/open', app, dl, hint);
}

function progressView(app, dl, p, work) {
  const key = app.id + '/' + dl.id;
  const box = el('div', { class: 'prog', dataset: { prog: key } },
    el('div', { class: 'bar' + (work ? ' work' : ''), role: 'progressbar', 'aria-valuemin': '0', 'aria-valuemax': '100' }, el('i')),
    el('div', { class: 'ptext', 'aria-live': 'off' }));
  setProgress(box, p);
  return box;
}

function progressText(p) {
  if (p.phase === 'joining') return 'Uniendo las partes en un solo archivo… ' + pct(p) + '%';
  if (p.phase === 'verifying') return 'Comprobando que el archivo esté intacto… ' + pct(p) + '%';
  let t = pct(p) + '% · ' + fmtSize(p.received) + ' de ' + fmtSize(p.total);
  if (p.speed > 0) {
    t += ' · ' + fmtSize(p.speed) + '/s';
    const eta = fmtEta((p.total - p.received) / p.speed);
    if (eta) t += ' · ' + eta;
  }
  if (p.parts > 1) t += ' · parte ' + p.part + ' de ' + p.parts;
  return t;
}

function setProgress(box, p) {
  const bar = $('.bar', box);
  const w = pct(p);
  $('i', bar).style.width = w + '%';
  bar.setAttribute('aria-valuenow', String(w));
  $('.ptext', box).textContent = progressText(p);
}

const hasUpdate = (p) => !!p.update;

// La versión que tiene bajada fue retirada: lo que se ofrece es volver a una anterior.
const withdrawn = (app, p) => !!p.oldVersion && (app.withdrawn || []).includes(p.oldVersion);

// Qué decirle a quien tiene una versión vieja bajada con OpenHub.
function updateNote(app, p) {
  let t;
  if (withdrawn(app, p)) {
    t = 'El autor retiró la v' + p.oldVersion + ' que tenés. Podés volver a la v' + app.version + '.';
  } else if (p.oldVersion && p.oldVersion === app.version) {
    t = 'Se publicó un archivo nuevo de la versión ' + app.version + '.';
  } else {
    t = 'Tenés ' + (p.oldVersion ? 'la v' + p.oldVersion : 'una versión anterior')
      + (app.version ? ' y ya está la v' + app.version + '.' : ' y hay una versión nueva.');
  }
  return el('p', { class: 'upd-note', role: 'status' }, t);
}

// Qué pasó con la versión anterior cuando esta descarga fue una actualización.
function replacedNote(dl, p) {
  const r = p.replaced;
  if (!r) return null;
  let t = 'Actualizada desde ' + (r.version ? 'la v' + r.version : 'la versión anterior') + '.';
  if (r.deleted) t += ' Borré el instalador anterior (' + r.path.split(/[\\/]/).pop() + ') porque ya no hace falta.';
  else if (r.path) t += ' La anterior sigue en: ' + r.path;
  if (dl.kind === 'installer') t += ' Abrí el instalador para terminar de actualizar la app.';
  return el('p', { class: 'hint' }, t);
}

function verifyBadge(p) {
  if (p.verified === 'published') return el('span', { class: 'badge ok' }, ic('check'), 'SHA-256 verificado con la huella del autor');
  if (p.verified === 'none') return el('span', { class: 'badge note' }, ic('check'), 'Tamaño y formato comprobados');
  return el('span', { class: 'badge warn' }, 'Sin verificar: el archivo ya estaba en la carpeta');
}

// Borrar lo que se bajó, con una segunda pregunta antes. No desinstala nada.
function deleteControl(app, dl) {
  const key = app.id + '/' + dl.id;
  const partial = !hasFile(dl.progress) && dl.progress.received > 0;
  const redraw = () => { renderView(); renderDialog(); };
  if (S.confirm !== key) {
    return el('button', { type: 'button', class: 'more del', onclick: () => { S.confirm = key; redraw(); } },
      partial ? 'Descartar lo bajado' : 'Borrar el archivo');
  }
  const yes = async () => {
    S.confirm = '';
    try {
      const r = await api('/api/delete', { app: app.id, dl: dl.id });
      toast(r.files ? 'Borrado. Liberaste ' + fmtSize(r.bytes) + '.' : 'Listo.');
    } catch (e) { toast(e.message, true); }
    await refresh().catch(() => {});
    redraw();
    schedule();
  };
  return el('div', { class: 'confirm', role: 'group', 'aria-label': 'Confirmar el borrado' },
    el('p', null, partial ? '¿Descartar lo que se bajó de ' + app.name + '? Después vas a tener que empezar de cero.'
      : '¿Borrar el archivo que bajaste de ' + app.name + '?' + (dl.kind === 'installer' ? ' Esto no desinstala la app.' : '')),
    el('div', { class: 'btnrow' },
      btn('Sí, borrar', 'danger', yes),
      btn('Cancelar', 'ghost', () => { S.confirm = ''; redraw(); })));
}

function actionArea(app, dl) {
  const p = dl.progress;
  const box = el('div', { class: 'actions', dataset: { key: app.id + '/' + dl.id } });
  switch (p.phase) {
    case 'idle':
      if (hasUpdate(p)) {
        box.append(updateNote(app, p));
        box.append(btn((withdrawn(app, p) ? 'Volver' : 'Actualizar') + (app.version ? ' a v' + app.version : '') + ' · ' + fmtSize(dl.size), 'green', () => act('/api/download', app, dl), 'refresh'));
        break;
      }
      box.append(btn('Descargar · ' + fmtSize(dl.size), 'green', () => act('/api/download', app, dl), 'download'));
      break;
    case 'partial':
      if (hasUpdate(p)) box.append(updateNote(app, p));
      box.append(btn((hasUpdate(p) ? 'Reanudar la actualización · ' : 'Reanudar · ') + pct(p) + '%', 'green', () => act('/api/download', app, dl), 'download'));
      box.append(el('p', { class: 'hint' }, 'Quedó a medias: sigue desde donde quedó.'));
      break;
    case 'error':
      if (hasUpdate(p)) box.append(updateNote(app, p));
      box.append(el('div', { class: 'err', role: 'alert' }, p.error));
      box.append(btn((p.received > 0 ? 'Reanudar' : 'Reintentar') + (hasUpdate(p) ? ' la actualización' : ''), 'green', () => act('/api/download', app, dl), 'download'));
      break;
    case 'downloading':
      box.append(progressView(app, dl, p, false));
      box.append(el('div', { class: 'btnrow' }, btn('Pausar', 'ghost', () => act('/api/pause', app, dl))));
      break;
    case 'joining':
    case 'verifying':
      box.append(progressView(app, dl, p, true));
      break;
    case 'done': {
      box.append(verifyBadge(p));
      const rn = replacedNote(dl, p);
      if (rn) box.append(rn);
      const row = el('div', { class: 'btnrow' });
      if (dl.kind === 'installer' || dl.kind === 'program') {
        row.append(btn(dl.kind === 'installer' ? 'Abrir instalador' : 'Abrir programa', 'green', () => openDl(app, dl)));
      }
      row.append(btn('Mostrar en carpeta', 'ghost', () => act('/api/reveal', app, dl)));
      box.append(row);
      break;
    }
  }
  return box;
}

// «Nueva»: apareció en la lista hace poco y todavía no la bajaste.
const isNew = (app) => app.new && app.downloads.every((d) => d.progress.phase === 'idle' && !hasUpdate(d.progress));

function appCard(app) {
  const dl = primary(app);
  const oss = osChips(app);
  const chips = oss.map(osName);
  if (oss.length === 1) chips.push(kindName(dl.kind));
  chips.push(fmtSize(dl.size));
  const sub = [app.category, app.version ? 'v' + app.version : null].filter(Boolean).join(' · ');
  return el('li', { class: 'card', id: 'app-' + app.id },
    el('button', { type: 'button', class: 'card-head', 'aria-label': 'Ver detalles de ' + app.name, onclick: () => openDialog(app.id) },
      el('img', { src: iconSrc(app), alt: '' }),
      el('div', { style: 'min-width:0' }, el('h3', null, app.name), el('p', { class: 'sub' }, sub),
        app.downloads.some((d) => hasUpdate(d.progress)) ? el('span', { class: 'badge upd' }, ic('refresh'), 'Actualización disponible')
          : isNew(app) ? el('span', { class: 'badge new' }, 'Nueva') : null)),
    el('p', { class: 'desc' }, app.description),
    el('ul', { class: 'chips', 'aria-label': 'Datos de ' + app.name }, chips.map((c) => el('li', null, c))),
    actionArea(app, dl),
    app.downloads.length > 1 || app.details.length > 1
      ? el('button', { type: 'button', class: 'more', onclick: () => openDialog(app.id) }, 'Detalles y otras descargas') : null);
}
