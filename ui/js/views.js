'use strict';
// Las pantallas del menú.

/* ================================================================ vistas */

function viewHome() {
  const d = S.d;
  const feat = d.apps.find((a) => a.featured) || d.apps[0];
  const fdl = primary(feat);
  const hero = el('section', { class: 'hero', 'aria-labelledby': 'hero-title' },
    el('img', { src: 'assets/hero-castle.svg', alt: '' }),
    el('div', { class: 'hero-body' },
      el('h1', { id: 'hero-title' }, el('img', { src: 'assets/wordmark.svg', alt: 'OpenHub' })),
      el('p', null, 'Descubrí, descargá y usá apps increíbles', el('br'), 'creadas con IA y por la comunidad'),
      el('button', { type: 'button', class: 'btn-hero', onclick: () => go('explore') },
        el('img', { src: 'assets/rocket.svg', alt: '' }), 'Explorar Apps', ic('arrow'))));
  const oss = osChips(feat).map(osName).join(' y ');
  const featured = el('section', { class: 'featured', 'aria-labelledby': 'feat-title' },
    el('h2', { id: 'feat-title' }, ic('star'), 'Apps Destacadas'),
    el('article', { class: 'feat-card' },
      el('img', { src: iconSrc(feat), alt: '' }),
      el('div', { class: 'info' },
        el('h3', null, feat.name),
        el('p', null, feat.tagline),
        el('p', { class: 'meta' }, 'Versión ' + feat.version + ' · ' + oss),
        el('button', { type: 'button', class: 'more', onclick: () => openDialog(feat.id) }, 'Ver detalles')),
      el('div', { style: 'flex: 1 1 100%' }, actionArea(feat, fdl))));

  const news = el('section', { class: 'panel', id: 'nuevas', 'aria-labelledby': 'new-title', style: 'flex: 999 1 520px' },
    el('h2', { id: 'new-title' }, el('img', { src: 'assets/fire.svg', alt: '' }), 'Nuevas Apps'),
    el('ul', { class: 'grid' }, d.apps.map(appCard)));

  const counts = {};
  for (const a of d.apps) counts[a.category] = (counts[a.category] || 0) + 1;
  const cats = el('section', { class: 'cats', 'aria-labelledby': 'cat-title' },
    el('h2', { id: 'cat-title' }, el('img', { src: 'assets/tag.svg', alt: '' }), 'Categorías'),
    el('ul', null, d.categories.map((c) => {
      const n = counts[c] || 0;
      const icon = el('img', { src: 'assets/' + (CAT_ICON[c] || 'cat-tools') + '.svg', alt: '' });
      return n > 0
        ? el('li', null, el('button', { type: 'button', 'aria-label': c + ', ' + n + (n === 1 ? ' app' : ' apps'), onclick: () => go('explore', { cat: c }) }, icon, c, el('span', { class: 'n', 'aria-hidden': 'true' }, n)))
        : el('li', null, el('div', null, icon, c, el('span', { class: 'n' }, 0)));
    })));
  return [el('div', { class: 'row' }, hero, featured), el('div', { class: 'row' }, news, cats)];
}

function viewExplore() {
  const d = S.d;
  const results = el('ul', { class: 'grid', id: 'results' });
  const input = el('input', { id: 'q', type: 'search', placeholder: 'Buscar apps', autocomplete: 'off', 'aria-label': 'Buscar apps', value: S.q });
  input.addEventListener('input', () => { S.q = input.value; fillResults(results); });
  const filters = el('div', { class: 'filters', role: 'group', 'aria-label': 'Categorías' });
  const mk = (label, cat) => el('button', { type: 'button', 'aria-pressed': String(S.cat === cat), onclick: () => { S.cat = cat; renderView(); } }, label);
  filters.append(mk('Todas', ''));
  const counts = {};
  for (const a of d.apps) counts[a.category] = (counts[a.category] || 0) + 1;
  for (const c of d.categories) if (counts[c]) filters.append(mk(c + ' (' + counts[c] + ')', c));
  fillResults(results);
  return [
    el('h1', { class: 'page-title' }, 'Explorar'),
    el('div', { class: 'toolbar' }, el('div', { class: 'search' }, ic('search'), input), filters),
    results,
  ];
}

// «boveda» encuentra «Bóveda».
const fold = (s) => String(s || '').normalize('NFD').replace(/[\u0300-\u036f]/g, '').toLowerCase();

function fillResults(ul) {
  const words = fold(S.q).split(/\s+/).filter(Boolean);
  const list = S.d.apps.filter((a) => (!S.cat || a.category === S.cat)
    && (() => {
      const text = fold([a.name, a.category, a.description, a.tagline, ...(a.details || [])].join(' '));
      return words.every((w) => text.includes(w));
    })());
  if (!list.length) {
    ul.replaceChildren(el('li', { class: 'empty', style: 'grid-column: 1 / -1' }, 'No encontré apps con ese filtro.',
      el('button', { type: 'button', class: 'btn btn-ghost', onclick: () => { S.q = ''; S.cat = ''; renderView(); } }, 'Ver todas')));
    return;
  }
  ul.replaceChildren(...list.map(appCard));
}

function viewMine() {
  const rows = [];
  for (const a of S.d.apps) for (const dl of a.downloads) {
    const p = dl.progress;
    if (p.phase === 'idle' && !hasUpdate(p)) continue;
    const where = hasFile(p) ? p.path : (hasUpdate(p) ? 'Versión anterior en: ' + p.oldPath : null);
    rows.push(el('li', { class: 'item' },
      el('img', { src: iconSrc(a), alt: '' }),
      el('div', { class: 'info' },
        el('h3', null, a.name + (a.downloads.length > 1 ? ' · ' + dl.label : '')),
        el('p', { class: 'file' }, dl.filename + ' · ' + fmtSize(dl.size)),
        where ? el('p', { class: 'file' }, where) : null),
      el('div', { class: 'mine-actions' }, actionArea(a, dl),
        !isBusy(p) ? deleteControl(a, dl) : null)));
  }
  return [
    el('h1', { class: 'page-title' }, 'Mis Apps'),
    el('p', { class: 'lead' }, 'Lo que descargaste con OpenHub. Los archivos están en: ' + S.d.downloadDir),
    rows.length ? el('ul', { class: 'list' }, rows)
      : el('div', { class: 'empty' }, 'Todavía no descargaste nada.', el('button', { type: 'button', class: 'btn btn-purple', onclick: () => go('explore') }, 'Explorar apps')),
  ];
}

// Pone a bajar todas las versiones nuevas. Sólo descarga: los instaladores los abre la persona.
async function updateAll(list) {
  let failed = 0;
  for (const [app, dl] of list) {
    try { await api('/api/download', { app: app.id, dl: dl.id }); }
    catch (e) { failed++; toast(app.name + ': ' + e.message, true); }
  }
  if (!failed) toast('Bajando ' + list.length + ' actualizaciones…');
  await refresh().catch(() => {});
  schedule();
}

function viewUpdates() {
  let pending = 0;
  const rows = [];
  const todo = [];
  for (const a of S.d.apps) {
    const main = primary(a);
    for (const dl of a.downloads) {
      const p = dl.progress;
      // Una fila por la descarga principal de cada app, y también por cualquier otra que ya hayas tocado.
      if (dl !== main && p.phase === 'idle' && !hasUpdate(p)) continue;
      let got = '—', state = 'No descargada', cell = null;
      if (isBusy(p)) {
        got = hasUpdate(p) ? (p.oldVersion ? 'v' + p.oldVersion : 'sin dato') : '—';
        state = hasUpdate(p) ? 'Actualizando…' : 'Descargando…';
        cell = progressView(a, dl, p, p.phase !== 'downloading');
      } else if (hasUpdate(p)) {
        pending++;
        todo.push([a, dl]);
        got = p.oldVersion ? 'v' + p.oldVersion : 'sin dato';
        state = p.phase === 'partial' || p.phase === 'error' ? 'Actualización a medias' : 'Hay una versión nueva';
        cell = btn(p.phase === 'partial' || p.phase === 'error' ? 'Reanudar' : 'Actualizar', 'green', () => act('/api/download', a, dl), 'refresh');
      } else if (hasFile(p)) {
        got = p.version ? 'v' + p.version : (a.version ? 'sin dato' : 'sin número de versión');
        state = a.version ? 'Al día' : 'Descargada';
      } else if (p.phase !== 'idle') {
        state = 'Descarga sin terminar';
      }
      rows.push(el('tr', null,
        el('td', { class: 'app' }, el('div', null, el('img', { src: iconSrc(a), alt: '' }),
          el('span', null, a.name, a.downloads.length > 1 ? el('small', null, dl.label) : null,
            hasUpdate(p) && a.changes && a.changes.length
              ? el('details', { class: 'changes', open: S.openNews.has(a.id), ontoggle: (e) => { if (e.target.open) S.openNews.add(a.id); else S.openNews.delete(a.id); } },
                el('summary', null, 'Novedades (' + a.changes.length + ')'), el('ul', { class: 'dots' }, a.changes.map((t) => el('li', null, t)))) : null))),
        el('td', null, a.version ? 'v' + a.version : 'sin número de versión'),
        el('td', null, got), el('td', null, state), el('td', { class: 'act' }, cell)));
    }
  }
  return [
    el('h1', { class: 'page-title' }, 'Actualizaciones'),
    el('p', { class: 'lead' }, 'Acá ves si hay una versión nueva de las apps que ya descargaste. ' + (S.d.remote && S.d.remote.enabled
      ? 'OpenHub revisa por internet si hay versiones o apps nuevas cada vez que lo abrís y cada media hora mientras está abierto. Cuando hay una, la app aparece con el botón «Actualizar».'
      : 'Este OpenHub no consulta una lista por internet: las versiones nuevas llegan con cada versión de OpenHub. Cuando llega una, la app aparece con el botón «Actualizar».')),
    S.d.remote && S.d.remote.enabled ? remoteLine() : null,
    pending > 0 ? el('p', { class: 'upd-note', role: 'status' }, (pending === 1 ? 'Hay 1 descarga con una versión nueva.' : 'Hay ' + pending + ' descargas con una versión nueva.')) : null,
    todo.length > 1 ? el('div', { class: 'btnrow all-upd' }, btn('Actualizar todo (' + todo.length + ')', 'green', () => updateAll(todo), 'refresh')) : null,
    el('div', { class: 'section' }, el('div', { class: 'tablewrap' }, el('table', null,
      el('thead', null, el('tr', null, ['App', 'En el catálogo', 'Descargada', 'Estado', ''].map((t) => el('th', null, t)))),
      el('tbody', null, rows)))),
  ];
}

function remoteLine() {
  const r = S.d.remote;
  const when = r.checked ? new Date(r.checked).toLocaleTimeString('es-AR', { hour: '2-digit', minute: '2-digit' }) : null;
  let text;
  if (r.error) text = r.error;
  else if (r.source === 'online') text = 'La lista de apps está al día' + (when ? ' (revisada a las ' + when + ')' : '') + '.';
  else if (r.source === 'guardada') text = 'Estás usando la última lista de apps que se bajó' + (r.ok && when ? ' (revisada a las ' + when + ')' : '') + '.';
  else text = r.ok ? 'La lista de apps está al día.' : 'Todavía no se consultó la lista de apps online.';
  return el('p', { class: r.error ? 'warn-note' : 'upd-note', role: 'status', id: 'remote-line' }, text + ' ',
    btn('Buscar novedades ahora', 'ghost', async () => {
      try { await api('/api/catalog/refresh', {}); toast('Consultando la lista de apps…'); } catch (e) { toast(e.message, true); }
      setTimeout(() => refresh().catch(() => {}), 2500);
    }));
}

function viewSettings() {
  const d = S.d;
  const input = el('input', { id: 'dir', type: 'text', value: d.downloadDir, spellcheck: 'false', 'aria-label': 'Carpeta de descargas' });
  const save = async () => {
    try {
      const r = await api('/api/config', { downloadDir: input.value });
      toast('Listo. Las descargas nuevas van a ' + r.downloadDir);
    } catch (e) { toast(e.message, true); }
    await refresh().catch(() => {});
  };
  return [
    el('h1', { class: 'page-title' }, 'Configuración'),
    el('div', { class: 'section' },
      el('h2', null, 'Carpeta de descargas'),
      el('p', null, 'Cada app se guarda en su propia subcarpeta. Escribí o pegá la ruta completa de la carpeta que quieras usar.'),
      el('div', { class: 'form' },
        el('label', { for: 'dir' }, 'Ruta de la carpeta'),
        input,
        el('div', { class: 'btnrow' },
          btn('Guardar', 'purple', save),
          btn('Usar la de siempre', 'ghost', async () => {
            try { const r = await api('/api/config', { reset: true }); toast('Listo. Las descargas nuevas van a ' + r.downloadDir); } catch (e) { toast(e.message, true); }
            await refresh().catch(() => {});
          }),
          btn('Abrir la carpeta', 'ghost', () => api('/api/openfolder', {}).catch((e) => toast(e.message, true)))),
        el('p', { class: 'hint' }, 'Los archivos que ya descargaste no se mueven. Para cambiar de carpeta no tiene que haber descargas en curso.'))),
    el('div', { class: 'section' },
      el('h2', null, 'Lista de apps online'),
      d.remote && d.remote.enabled
        ? [el('p', null, d.remote.signed
          ? 'OpenHub consulta por internet la lista de apps y sus versiones. La lista viene firmada por quien publica las apps: si la firma no coincide, OpenHub la ignora y sigue con la última que sirvió.'
          : 'OpenHub consulta la lista de apps y sus versiones en el repositorio de GitHub de quien las publica. Si no puede leerla, sigue con la última que sirvió.'), remoteLine(),
          d.remote.seq ? el('p', { class: 'hint' }, 'Lista número ' + d.remote.seq + (d.remote.keyId ? ' · llave ' + d.remote.keyId : '')) : null]
        : el('p', null, 'Este OpenHub no consulta una lista por internet: las apps nuevas y las versiones nuevas llegan con cada versión de OpenHub.')),
  ];
}

function viewAbout() {
  const d = S.d;
  const sample = d.apps.flatMap((a) => a.downloads).find((x) => x.os === 'windows' && x.kind === 'installer' && x.sha256);
  const certutil = 'certutil -hashfile "' + (sample ? sample.filename : 'nombre-del-instalador.exe') + '" SHA256';
  return [
    el('h1', { class: 'page-title' }, 'Acerca de OpenHub'),
    el('div', { class: 'section' },
      el('h2', null, 'OpenHub ' + d.version),
      el('p', null, 'Un lugar para descargar y probar apps creadas con IA. OpenHub baja los archivos, junta las partes cuando una app viene dividida, comprueba que lleguen intactos y te deja abrirlos.')),
    el('div', { class: 'cols' },
      el('div', { class: 'section' },
        el('h2', null, ic('shield'), 'Cómo cuida tus descargas'),
        el('ul', { class: 'dots' },
          el('li', null, 'Si el autor publicó la huella SHA-256 del archivo, OpenHub la compara y borra la descarga si no coincide.'),
          el('li', null, 'Si no hay huella publicada, comprueba el tamaño y que sea un programa de Windows, y te muestra la huella que calculó.'),
          el('li', null, 'Antes de abrir un programa o instalador vuelve a calcular su huella y no lo abre si el contenido cambió.'),
          el('li', null, 'Cuando actualizás una app, borra el instalador anterior sólo si es uno que bajó OpenHub y sigue intacto. Nunca toca archivos que modificaste o que pusiste vos.'),
          el('li', null, 'Marca los archivos como «bajados de internet», así Windows mantiene sus avisos de seguridad.'),
          S.d.remote && S.d.remote.enabled && !S.d.remote.signed ? el('li', null, 'La lista de apps se baja por conexión segura del repositorio de GitHub de quien publica OpenHub. Sólo puede ofrecer descargas, nunca cambiar el programa OpenHub.') : null,
          S.d.remote && S.d.remote.signed ? el('li', null, 'La lista de apps online viene firmada. Si la firma no coincide, o la lista es más vieja que la que ya usás, OpenHub la ignora. Además, las apps que se publican en la lista siempre traen su huella SHA-256.') : null,
          el('li', null, 'Todo pasa en tu PC: OpenHub sólo se conecta a Google Drive y a GitHub, para bajar los archivos' + (S.d.remote && S.d.remote.enabled ? ' y consultar la lista de apps.' : '.')))),
      el('div', { class: 'section', id: 'antes' },
        el('h2', null, ic('shield'), 'Antes de instalar'),
        el('h3', null, '¿Windows dice «Windows protegió su PC»?'),
        el('p', null, 'Pasa con programas que todavía no tienen firma digital. Si confiás en el origen, tocá «Más información» y después «Ejecutar de todas formas».'),
        el('h3', null, 'Comprobar la huella a mano'),
        el('p', null, 'Abrí «Símbolo del sistema» en la carpeta del instalador, ejecutá este comando y compará el resultado con la huella que muestra OpenHub:'),
        el('code', null, certutil))),
    el('div', { class: 'section' },
      el('h2', null, 'Dónde se guarda todo'),
      el('p', null, 'Descargas: ' + d.downloadDir),
      el('p', null, 'Datos de OpenHub: ' + d.dataDir),
      el('div', { class: 'btnrow', style: 'display:flex;gap:8px;flex-wrap:wrap' },
        btn('Mostrar el registro', 'ghost', () => api('/api/openlog', {}).catch((e) => toast(e.message, true))))),
  ];
}
