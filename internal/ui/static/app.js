// twintree web interface. Plain ES module, talks to the local server only.

const params = new URLSearchParams(location.hash.slice(1));
const token = params.get('t') || sessionStorage.getItem('twintree-token') || '';
sessionStorage.setItem('twintree-token', token);
history.replaceState(null, '', location.pathname);

const $ = (sel) => document.querySelector(sel);
const h = (s) => String(s ?? '').replace(/[&<>"']/g, (c) =>
  ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));

async function api(path, body) {
  const opt = { headers: { 'X-Twintree-Token': token } };
  if (body !== undefined) {
    opt.method = 'POST';
    opt.headers['Content-Type'] = 'application/json';
    opt.body = JSON.stringify(body);
  }
  const res = await fetch(path, opt);
  const data = await res.json().catch(() => ({}));
  if (!res.ok) throw new Error(data.error || res.statusText);
  return data;
}

let state = null;
let results = null;
let tab = 'start';
let jobsDone = null; // finished jobs seen so far
const view = { groupFilter: '', onlyOpen: false, groupLimit: 50, pairFilter: '', pairLimit: 30 };

// ---------- notices and dialogs ----------

function notice(text, isError) {
  const el = $('#notice');
  el.textContent = text;
  el.className = 'notice' + (isError ? ' err' : '');
  if (!text) el.classList.add('hidden');
}

function confirmBox(title, text, okLabel) {
  const d = $('#confirm');
  $('#cf-title').textContent = title;
  $('#cf-text').textContent = text;
  $('#cf-ok').textContent = okLabel;
  d.returnValue = '';
  d.showModal();
  return new Promise((resolve) => {
    d.addEventListener('close', () => resolve(d.returnValue === 'ok'), { once: true });
  });
}

async function act(fn) {
  try {
    notice('');
    await fn();
  } catch (e) {
    notice(e.message, true);
  }
}

// ---------- state polling ----------

async function refresh() {
  let next;
  try {
    next = await api('/api/state');
  } catch (e) {
    notice('Keine Verbindung zu twintree. Läuft das Programm noch?', true);
    return;
  }
  // Responses can overtake each other; never go back to an older state.
  if (state && next.jobs_done < state.jobs_done) return;
  state = next;
  const running = !!state.job;
  $('#jobbar').classList.toggle('hidden', !running);
  if (running) {
    const label = { scan: 'Scan: ', move: 'Verschieben: ' }[state.job.kind] || 'Aufräumen: ';
    $('#jobtext').textContent = label + (state.job.progress || 'startet …');
  }
  if (jobsDone !== null && state.jobs_done > jobsDone) {
    jobsDone = state.jobs_done;
    if (state.error) notice(state.error, true);
    else if (state.message) notice(state.message);
    await loadResults();
    xInvalidate();
    cv.data = null;
    if (tab === 'clean') await renderClean(true);
    if (tab === 'cleanup') await renderCleanup(true);
    if (tab === 'trash') await renderTrash();
  }
  jobsDone = state.jobs_done;
  $('#n-groups').textContent = state.has_index ? state.groups : '';
  $('#n-pairs').textContent = state.has_index ? state.pairs : '';
  $('#n-plan').textContent = state.plan_count || '';
  $('#n-trash').textContent = state.trash_count || '';
  $('#version').textContent = 'twintree ' + state.version + ' · Daten in ' + state.data_dir;
  if (tab === 'start') renderStart();
}

function poll() {
  refresh().finally(() => setTimeout(poll, state && state.job ? 1000 : 4000));
}

async function loadResults() {
  results = await api('/api/results');
  if (tab === 'copies') renderCopies();
  if (tab === 'versions') renderVersions();
}

// ---------- tabs ----------

function showTab(name) {
  tab = name;
  for (const b of document.querySelectorAll('#tabs button')) b.classList.toggle('active', b.dataset.tab === name);
  for (const s of document.querySelectorAll('main section')) s.classList.toggle('hidden', s.id !== 'tab-' + name);
  if (name === 'start') renderStart(true);
  if (name === 'explore') renderExplore();
  if (name === 'clean') renderClean();
  if (name === 'copies') renderCopies();
  if (name === 'versions') renderVersions();
  if (name === 'cleanup') renderCleanup();
  if (name === 'trash') renderTrash();
}

for (const b of document.querySelectorAll('#tabs button')) b.addEventListener('click', () => showTab(b.dataset.tab));

// ---------- start: folders, settings, scan ----------

let startBuilt = false;

function renderStart(force) {
  const el = $('#tab-start');
  if (!state) return;
  const s = state.settings;
  const running = !!state.job;
  // Rebuild the form only when needed, so typing is not interrupted.
  if (!startBuilt || force) {
    startBuilt = true;
    el.innerHTML = `
      <h2>Ordner durchsuchen</h2>
      <p class="muted">Wähle die Ordner oder Freigaben, die verglichen werden sollen. Mehrere Ordner werden
        auch untereinander verglichen. twintree ändert beim Scannen nichts.</p>
      <div class="row" style="margin:12px 0">
        <span class="muted">Wo wird gesucht?</span>
        <div class="seg" id="mode">
          <button data-mode="local">Über das Netzwerk</button>
          <button data-mode="ssh">Direkt auf der NAS (SSH)</button>
        </div>
      </div>
      <div class="card" id="local-card">
        <h3>Ordner</h3>
        <ul class="roots" id="roots"></ul>
        <div class="row">
          <input type="text" id="root-input" placeholder="Pfad, z. B. \\\\truenas\\daten oder /Volumes/daten">
          <button id="root-add">Hinzufügen</button>
          <button id="root-browse">Durchsuchen …</button>
        </div>
      </div>
      <div class="card" id="ssh-card">
        <h3>NAS</h3>
        <p class="muted">twintree kopiert sich kurz auf die NAS und vergleicht dort direkt auf den Platten. Über das
          Netzwerk geht nur das Ergebnis (wenige MB). Dafür muss SSH auf der NAS eingeschaltet sein (bei UniFi in den
          Einstellungen der Konsole; dort legst du auch das Passwort fest, Benutzer ist <code>root</code>).</p>
        <div class="grid">
          <label>Adresse der NAS<input type="text" id="ssh-host" value="${h(s.ssh.host)}" placeholder="z. B. 192.168.1.10"></label>
          <label>Benutzer<input type="text" id="ssh-user" value="${h(s.ssh.user || 'root')}"></label>
          <label>Passwort (wird nicht gespeichert)<input type="password" id="ssh-pass" autocomplete="off"
            placeholder="${state.connected ? 'eingegeben – nur zum Ändern neu eintippen' : ''}"></label>
        </div>
        <details>
          <summary>Erweitert</summary>
          <div class="grid">
            <label>Port<input type="number" id="ssh-port" value="${s.ssh.port || 22}"></label>
            <label>Schlüsseldatei statt Passwort (optional)<input type="text" id="ssh-key" value="${h(s.ssh.key_file)}" placeholder="~/.ssh/id_ed25519"></label>
          </div>
        </details>
        <div class="row" style="margin-top:10px">
          <button class="primary" id="ssh-connect">Verbinden</button>
          <span class="muted" id="ssh-status"></span>
        </div>
        <div id="ssh-shares"></div>
        <h3 style="margin-top:16px">Ordner auf der NAS</h3>
        <p class="muted">Zum Aufräumen braucht twintree zusätzlich den Netzwerkpfad, unter dem dein Rechner denselben
          Ordner erreicht (die verbundene Freigabe). Die Ordner werden dann wie gewohnt über die Freigabe in den
          Papierkorb verschoben. Ohne Netzwerkpfad kannst du alles ansehen und auswählen, aber nicht aufräumen.</p>
        <div id="rroots"></div>
        <div class="row"><button id="ssh-browse">Ordner auf der NAS durchsuchen …</button></div>
      </div>
      <div class="card">
        <h3>Einstellungen</h3>
        <div class="grid">
          <label>Ordner kleiner als … ignorieren<input type="text" id="set-min" value="${h(s.min_size)}"></label>
          <label>Ähnliche Ordner ab … % zeigen<input type="number" id="set-sim" min="1" max="100" value="${Math.round(s.similar * 100)}"></label>
          <label>Höchstens … ähnliche Paare<input type="number" id="set-pairs" min="10" value="${s.max_pairs}"></label>
        </div>
        <label class="check"><input type="checkbox" id="set-verify" ${s.verify_content ? 'checked' : ''}>
          <span>Vor dem Verschieben den Inhalt erneut komplett prüfen<br><span class="muted">Sicherer, liest aber beide
          Kopien noch einmal ganz (über VPN langsam). Ohne diese Option wird geprüft, ob Anzahl und Größe der Dateien
          noch zum Scan passen.</span></span></label>
        <details>
          <summary>Erweitert</summary>
          <div class="grid">
            <label>Dateien gleichzeitig lesen<input type="number" id="set-workers" min="1" max="64" value="${s.workers}"></label>
            <label>Ordner gleichzeitig auflisten<input type="number" id="set-walkers" min="1" max="128" value="${s.walkers}"></label>
          </div>
          <p class="muted">Über VPN eher 2 Dateien gleichzeitig, im LAN 4, direkt auf der NAS 8.</p>
          <label class="check"><input type="checkbox" id="set-defex" ${s.use_default_excludes ? 'checked' : ''}>
            <span>System-Dateien ignorieren<br><span class="muted">${h(state.default_excludes.join('  '))}</span></span></label>
          <label>Zusätzlich ignorieren (ein Name oder Muster pro Zeile, z. B. <code>*.tmp</code>)</label>
          <textarea id="set-excludes">${h((s.excludes || []).join('\n'))}</textarea>
        </details>
        <p class="muted" id="set-status"></p>
      </div>
      <div class="row">
        <button class="primary big" id="scan">Scan starten</button>
        <span class="muted" id="scan-hint"></span>
      </div>
      <div id="last"></div>`;
    $('#root-add').onclick = () => addRoot($('#root-input').value);
    $('#root-input').onkeydown = (e) => { if (e.key === 'Enter') addRoot($('#root-input').value); };
    $('#root-browse').onclick = () => openBrowser('');
    for (const b of document.querySelectorAll('#mode button')) {
      b.onclick = () => saveWith({ mode: b.dataset.mode });
    }
    for (const id of ['ssh-host', 'ssh-user', 'ssh-port', 'ssh-key']) {
      $('#' + id).addEventListener('change', () => saveWith({}));
    }
    $('#ssh-connect').onclick = () => sshConnect();
    $('#ssh-pass').onkeydown = (e) => { if (e.key === 'Enter') sshConnect(); };
    $('#ssh-browse').onclick = () => openBrowser('', true);
    for (const id of ['set-min', 'set-sim', 'set-pairs', 'set-verify', 'set-workers', 'set-walkers', 'set-defex', 'set-excludes']) {
      $('#' + id).addEventListener('change', saveSettings);
    }
    $('#scan').onclick = () => act(async () => {
      await api('/api/scan', {});
      await refresh();
    });
  }
  setHTML($('#roots'), s.roots.length
    ? s.roots.map((r, i) => `<li><span class="path">${h(r)}</span>
        <button class="small" data-rm="${i}" ${running ? 'disabled' : ''}>Entfernen</button></li>`).join('')
    : '<li class="muted">Noch keine Ordner.</li>');
  for (const b of document.querySelectorAll('[data-rm]')) {
    b.onclick = () => {
      const roots = s.roots.filter((_, i) => i !== Number(b.dataset.rm));
      saveSettings(null, roots);
    };
  }
  const ssh = s.mode === 'ssh';
  for (const b of document.querySelectorAll('#mode button')) b.classList.toggle('on', b.dataset.mode === s.mode);
  $('#local-card').classList.toggle('hidden', ssh);
  $('#ssh-card').classList.toggle('hidden', !ssh);
  setHTML($('#rroots'), s.remote_roots.length ? `<ul class="roots">${s.remote_roots.map((r, i) => `
      <li style="flex-wrap:wrap">
        <span class="path" style="flex:1 1 100%">NAS: ${h(r.nas)}</span>
        <input type="text" data-local="${i}" value="${h(r.local)}" placeholder="Netzwerkpfad, z. B. \\\\unas\\Fotos oder /Volumes/Fotos">
        <button class="small" data-rrm="${i}" ${running ? 'disabled' : ''}>Entfernen</button>
      </li>`).join('')}</ul>` : '<p class="muted">Noch keine Ordner. Verbinde dich und wähle eine Freigabe.</p>');
  for (const inp of document.querySelectorAll('[data-local]')) {
    inp.onchange = () => {
      const rr = s.remote_roots.map((r, i) => i === Number(inp.dataset.local) ? { ...r, local: inp.value } : r);
      saveWith({ remote_roots: rr });
    };
  }
  for (const b of document.querySelectorAll('[data-rrm]')) {
    b.onclick = () => saveWith({ remote_roots: s.remote_roots.filter((_, i) => i !== Number(b.dataset.rrm)) });
  }
  $('#scan').disabled = running || (ssh ? !s.remote_roots.length : !s.roots.length);
  $('#scan').textContent = state.has_index ? 'Neu scannen' : 'Scan starten';
  $('#scan-hint').textContent = state.has_index
    ? 'Ein neuer Scan liest nur Dateien, die neu sind oder sich geändert haben.' : '';
  setHTML($('#last'), state.has_index ? `
    <div class="card">
      <h3>Letzter Scan: ${h(new Date(state.scanned).toLocaleString('de-DE'))}${state.remote ? ' · auf der NAS ' + h(state.remote) : ''}</h3>
      <p class="path">${state.roots.map(h).join('<br>')}</p>
      <div class="stats">
        <div class="stat"><b>${h(state.bytes)}</b><span>${state.files.toLocaleString('de-DE')} Dateien</span></div>
        <div class="stat"><b>${state.groups}</b><span>Gruppen mit Kopien</span></div>
        <div class="stat"><b>${state.pairs}</b><span>ähnliche Ordnerpaare</span></div>
        <div class="stat"><b>${state.decided}</b><span>davon entschieden</span></div>
      </div>
      ${state.errors_total ? `<details><summary>${state.errors_total} Dateien/Ordner nicht lesbar</summary>
        <ul>${state.scan_errors.map((e) => `<li>${h(e)}</li>`).join('')}</ul></details>` : ''}
      <div class="row"><button id="go-copies">Kopien ansehen</button><button id="go-versions">Versionen ansehen</button></div>
    </div>` : '');
  if (state.has_index) {
    $('#go-copies').onclick = () => showTab('copies');
    $('#go-versions').onclick = () => showTab('versions');
  }
}

// setHTML only touches the DOM when the content changed, so open details
// and focus survive the regular refresh.
function setHTML(el, html) {
  if (el.dataset.html !== html) {
    el.dataset.html = html;
    el.innerHTML = html;
  }
}

function currentSettings(roots) {
  const s = state.settings;
  return {
    ...s,
    ssh: {
      host: $('#ssh-host').value.trim(),
      user: $('#ssh-user').value.trim(),
      port: Number($('#ssh-port').value) || 22,
      key_file: $('#ssh-key').value.trim(),
    },
    roots: roots ?? s.roots,
    min_size: $('#set-min').value,
    similar: Number($('#set-sim').value) / 100,
    max_pairs: Number($('#set-pairs').value),
    verify_content: $('#set-verify').checked,
    workers: Number($('#set-workers').value),
    walkers: Number($('#set-walkers').value),
    use_default_excludes: $('#set-defex').checked,
    excludes: $('#set-excludes').value.split('\n'),
  };
}

function saveSettings(_e, roots) {
  return saveWith(roots ? { roots } : {});
}

async function saveWith(patch) {
  await act(async () => {
    const before = state.settings;
    const saved = await api('/api/settings', { ...currentSettings(), ...patch });
    state.settings = saved;
    $('#set-status').textContent = 'Gespeichert.';
    setTimeout(() => { const el = $('#set-status'); if (el) el.textContent = ''; }, 1500);
    if (before.min_size !== saved.min_size || before.similar !== saved.similar || before.max_pairs !== saved.max_pairs ||
        JSON.stringify(before.remote_roots) !== JSON.stringify(saved.remote_roots)) {
      await loadResults();
    }
    await refresh();
    renderStart();
  });
}

// ---------- SSH ----------

async function sshConnect() {
  await saveWith({});
  const status = $('#ssh-status');
  status.textContent = 'Verbinde … (beim ersten Mal wird twintree auf die NAS kopiert)';
  $('#ssh-connect').disabled = true;
  try {
    await act(async () => {
      let r = await api('/api/ssh/connect', { password: $('#ssh-pass').value });
      if (r.needs_trust) {
        const ok = await confirmBox(r.changed ? 'Achtung: Schlüssel der NAS hat sich geändert' : 'NAS zum ersten Mal verbinden',
          (r.changed
            ? 'Die NAS meldet sich mit einem anderen Schlüssel als beim letzten Mal. Das ist normal nach einer Neuinstallation oder einem Austausch der NAS – sonst nicht verbinden. '
            : 'Beim ersten Verbinden zeigt die NAS ihren Fingerabdruck. Er wird gespeichert, damit twintree später merkt, falls sich ein anderes Gerät als deine NAS ausgibt. ') +
          'Fingerabdruck: ' + r.fingerprint, 'Vertrauen und verbinden');
        if (!ok) { status.textContent = ''; return; }
        await api('/api/ssh/trust', { fingerprint: r.fingerprint });
        r = await api('/api/ssh/connect', { password: '' });
      }
      $('#ssh-pass').value = '';
      status.textContent = r.ok ? '✓ Verbunden.' : '';
      renderShares(r.shares || []);
      await refresh();
    });
  } finally {
    $('#ssh-connect').disabled = false;
    if (status.textContent.startsWith('Verbinde')) status.textContent = '';
  }
}

function renderShares(shares) {
  const have = new Set(state.settings.remote_roots.map((r) => r.nas));
  $('#ssh-shares').innerHTML = shares.length ? `
    <p class="muted" style="margin-top:12px">Gefundene Freigaben – zum Hinzufügen anklicken:</p>
    <div class="row">${shares.map((x, i) => `<button class="small" data-share="${i}" title="${h(x.path)}" ${have.has(x.path) ? 'disabled' : ''}>
      ${have.has(x.path) ? '✓ ' : '+ '}${h(x.name)}</button>`).join('')}</div>`
    : '<p class="muted">Keine Freigaben automatisch gefunden – bitte über „Ordner auf der NAS durchsuchen“ wählen. Auf der UNAS liegen sie unter <code>/volume/…/.srv/.unifi-drive/</code>; dafür muss der SSH-Benutzer root sein.</p>';
  for (const b of document.querySelectorAll('[data-share]')) {
    b.onclick = async () => { await addRemoteRoot(shares[b.dataset.share].path); renderShares(shares); };
  }
}

async function addRemoteRoot(nas) {
  if (state.settings.remote_roots.some((r) => r.nas === nas)) return;
  const sug = await api('/api/ssh/suggest?path=' + encodeURIComponent(nas)).catch(() => ({ local: '' }));
  await saveWith({ remote_roots: [...state.settings.remote_roots, { nas, local: sug.local || '' }] });
}

function addRoot(path) {
  path = path.trim().replace(/^["']|["']$/g, '');
  if (!path) return;
  if (state.settings.roots.includes(path)) return;
  saveSettings(null, [...state.settings.roots, path]).then(() => { const i = $('#root-input'); if (i) i.value = ''; });
}

// ---------- folder browser ----------

let brPath = '';
let brRemote = false;

async function openBrowser(path, remote) {
  const d = $('#browser');
  brRemote = !!remote;
  await act(async () => {
    const r = await api((remote ? '/api/ssh/browse?path=' : '/api/browse?path=') + encodeURIComponent(path));
    brPath = r.path;
    $('#br-path').textContent = (remote ? 'NAS: ' : '') + (r.path || 'Laufwerke und Freigaben');
    $('#br-take').disabled = !r.path || (remote && r.path === '/');
    $('#br-hint').classList.toggle('hidden', remote);
    const items = [];
    if (r.path && (r.parent || !remote)) items.push(`<li><button type="button" data-p="${h(r.parent)}">⬆︎ Übergeordneter Ordner</button></li>`);
    for (const e of r.dirs) items.push(`<li><button type="button" data-p="${h(e.path)}">📁 ${h(e.name)}</button></li>`);
    if (!r.dirs.length) items.push('<li class="muted" style="padding:8px">Keine Unterordner.</li>');
    $('#br-list').innerHTML = items.join('');
    for (const b of $('#br-list').querySelectorAll('button')) b.onclick = () => openBrowser(b.dataset.p, brRemote);
    if (!d.open) d.showModal();
  });
}

$('#browser').addEventListener('close', () => {
  if ($('#browser').returnValue !== 'take' || !brPath) return;
  if (brRemote) addRemoteRoot(brPath);
  else addRoot(brPath);
});

// ---------- browse ("Durchsuchen") ----------

const xv = { open: [], sel: null, file: null, cache: new Map(), sort: 'name', search: '', req: 0, built: false };

async function xList(path) {
  if (!xv.cache.has(path)) xv.cache.set(path, await api('/api/x/dir?path=' + encodeURIComponent(path)));
  return xv.cache.get(path);
}

function pctElsewhere(e) {
  if (!e.bytes) return e.unique ? 0 : 100;
  return Math.floor(100 * (1 - e.unique_bytes / e.bytes));
}

function dirDot(e) {
  if (!e.count) return '<span class="dot e" title="leer"></span>';
  if (!e.unique) return '<span class="dot g" title="alles darin gibt es auch anderswo"></span>';
  if (e.unique === e.count) return '<span class="dot" title="nur hier vorhanden"></span>';
  return `<span class="dot y" title="${pctElsewhere(e)} % auch anderswo"></span>`;
}

function fileDot(f) {
  if (!f.size) return '<span class="dot e" title="leere Datei"></span>';
  return f.copies ? `<span class="dot g" title="${f.copies} weitere Kopie(n)"></span>` : '<span class="dot" title="nur hier"></span>';
}

function sorted(list, key) {
  const l = [...list];
  if (xv.sort === 'size') l.sort((a, b) => b[key] - a[key]);
  return l;
}

async function renderExplore() {
  const el = $('#tab-explore');
  if (!state || !state.has_index) { el.innerHTML = '<p class="empty">Noch kein Scan. Starte ihn unter „Start“.</p>'; xv.built = false; return; }
  if (!xv.built) {
    el.innerHTML = `
      <h2>Durchsuchen</h2>
      <p class="muted">Alle gescannten Ordner wie im Finder oder Explorer. Klick einen Ordner an: rechts bzw. unten steht,
        wo sein Inhalt sonst noch liegt – auch unter anderem Namen – und was es nur dort gibt.</p>
      <div class="toolbar">
        <input type="search" id="x-search" placeholder="Ordner nach Namen suchen …" value="${h(xv.search)}">
        <div class="seg" id="x-sort"><button data-s="name">Name</button><button data-s="size">Größe</button></div>
      </div>
      <div class="legend"><span><span class="dot g"></span>alles auch anderswo</span>
        <span><span class="dot y"></span>teilweise anderswo</span><span><span class="dot"></span>nur hier</span></div>
      <div id="x-results"></div>
      <div class="crumbs" id="x-crumbs"></div>
      <div class="cols" id="x-cols"></div>
      <div id="x-detail"></div>`;
    xv.built = true;
    const s = $('#x-search');
    let timer;
    s.oninput = () => { clearTimeout(timer); timer = setTimeout(() => { xv.search = s.value; xSearch(); }, 250); };
    for (const b of document.querySelectorAll('#x-sort button')) b.onclick = () => { xv.sort = b.dataset.s; xCols(); };
    xSearch();
  }
  await xCols();
  xDetail();
}

async function xSearch() {
  const box = $('#x-results');
  if (!box) return;
  if (!xv.search.trim()) { box.innerHTML = ''; return; }
  await act(async () => {
    const r = await api('/api/x/search?q=' + encodeURIComponent(xv.search));
    box.innerHTML = `<div class="card"><h3>${r.length >= 200 ? 'Die 200 größten' : r.length} Ordner mit „${h(xv.search)}“</h3>
      <div class="xlist">${r.map((e) => `<div>${dirDot(e)}<a class="path" data-go="${h(e.path)}">${h(e.path)}</a>
        <span class="muted">${fmtBytes(e.bytes)} · ${e.count.toLocaleString('de-DE')} Dateien</span></div>`).join('') || '<p class="muted">Nichts gefunden.</p>'}</div></div>`;
    wireGo(box);
  });
}

function wireGo(box) {
  for (const a of box.querySelectorAll('[data-go]')) a.onclick = () => xReveal(a.dataset.go);
}

// xReveal opens the columns down to a folder and selects it.
async function xReveal(path) {
  await act(async () => {
    const r = await xList(path);
    xv.open = r.crumbs.map((c) => c.path);
    xv.sel = path;
    xv.file = null;
    await xCols();
    xDetail();
    $('#x-cols').scrollIntoView({ block: 'nearest' });
  });
}

async function xCols() {
  const box = $('#x-cols');
  if (!box) return;
  for (const b of document.querySelectorAll('#x-sort button')) b.classList.toggle('on', b.dataset.s === xv.sort);
  const chain = ['', ...xv.open];
  const lists = [];
  for (let k = 0; k < chain.length; k++) {
    try {
      lists.push(await xList(chain[k]));
    } catch (e) {
      // The folder went away (moved, cleaned up): stop there.
      xv.open = xv.open.slice(0, k - 1 < 0 ? 0 : k - 1);
      if (xv.sel && !xv.open.includes(xv.sel)) { xv.sel = xv.open[xv.open.length - 1] || null; xv.file = null; }
      break;
    }
  }
  box.innerHTML = lists.map((l, k) => {
    const next = chain[k + 1];
    const rows = sorted(l.dirs, 'bytes').map((e) => `<button class="xrow ${e.path === next ? 'sel' : ''}" data-dir="${h(e.path)}" data-k="${k}" title="${h(e.path)}">
        ${dirDot(e)}<span class="nm">${h(e.name)}</span><span class="sz muted">${fmtBytes(e.bytes)}</span><span class="muted">›</span></button>`);
    for (const f of sorted(l.files, 'size')) {
      const sel = xv.file && xv.file.i === f.i ? 'sel' : '';
      rows.push(`<button class="xrow file ${sel}" data-file="${f.i}" data-k="${k}" title="${h(f.name)}">
        ${fileDot(f)}<span class="nm">${h(f.name)}</span><span class="sz muted">${fmtBytes(f.size)}${f.copies ? ' · ×' + (f.copies + 1) : ''}</span></button>`);
    }
    if (l.more_files) rows.push(`<p class="muted" style="padding:6px 10px">… und ${l.more_files} weitere Dateien</p>`);
    if (!rows.length) rows.push('<p class="muted" style="padding:6px 10px">leer</p>');
    return `<div class="col">${rows.join('')}</div>`;
  }).join('');
  for (const b of box.querySelectorAll('[data-dir]')) {
    b.onclick = () => {
      const k = Number(b.dataset.k);
      xv.open = [...xv.open.slice(0, k), b.dataset.dir];
      xv.sel = b.dataset.dir;
      xv.file = null;
      xCols().then(xDetail);
    };
  }
  for (const b of box.querySelectorAll('[data-file]')) {
    b.onclick = () => {
      const k = Number(b.dataset.k);
      xv.open = xv.open.slice(0, k);
      xv.sel = null;
      xv.file = { i: Number(b.dataset.file), dir: chain[k] };
      xCols().then(xDetail);
    };
  }
  const crumbs = $('#x-crumbs');
  const last = lists[lists.length - 1];
  crumbs.innerHTML = last && last.crumbs.length ? last.crumbs.map((c) => `<a data-go="${h(c.path)}">${h(c.name)}</a>`).join(' › ') : '';
  wireGo(crumbs);
  box.scrollLeft = box.scrollWidth;
}

function relRow(e, extra) {
  return `<div>${dirDot(e)}<a class="path" data-go="${h(e.path)}">${h(e.path)}</a>
    <span class="muted">${extra || ''}${fmtBytes(e.bytes)} · ${e.count.toLocaleString('de-DE')} Dateien</span></div>`;
}

async function xDetail() {
  const box = $('#x-detail');
  if (!box) return;
  const req = ++xv.req;
  if (xv.file) {
    box.innerHTML = '<div class="card"><p class="muted">Lade …</p></div>';
    try {
      const f = await api(`/api/x/file?i=${xv.file.i}&dir=${encodeURIComponent(xv.file.dir)}`);
      if (req !== xv.req) return;
      box.innerHTML = `<div class="card"><h3>${h(f.name)}</h3><p class="muted">${fmtBytes(f.size)} · in <span class="path">${h(f.dir)}</span></p>
        ${f.empty ? '<p class="muted">Leere Datei.</p>' : f.places.length
          ? `<p class="good">Gleicher Inhalt noch ${f.places.length}-mal:</p><div class="xlist">${f.places.map((p) => `<div>
              <a class="path" data-go="${h(p.dir)}">${h(p.dir)}</a><span class="muted">als ${h(p.name)}</span></div>`).join('')}</div>`
          : '<p class="warn">Diese Datei gibt es nur hier.</p>'}</div>`;
      wireGo(box);
    } catch (e) { box.innerHTML = `<div class="card"><p class="bad">${h(e.message)}</p></div>`; }
    return;
  }
  if (!xv.sel) { box.innerHTML = '<p class="empty">Ordner oder Datei anklicken.</p>'; return; }
  const parent = xv.open[xv.open.length - 2] ?? '';
  let self;
  try { self = (await xList(parent)).dirs.find((d) => d.path === xv.sel); } catch (e) { /* listed below */ }
  if (!self) { box.innerHTML = ''; return; }
  const pct = pctElsewhere(self);
  const isRoot = !xv.open.slice(0, -1).length;
  box.innerHTML = `<div class="card">
    <div class="head"><h3 class="path" style="flex:1">${h(self.path)}</h3></div>
    <p>${self.count.toLocaleString('de-DE')} Dateien · ${fmtBytes(self.bytes)} ·
      ${!self.unique ? '<span class="good">alles darin gibt es auch anderswo</span>'
        : `<span class="${pct ? 'warn' : ''}">${pct} % auch anderswo, ${self.unique.toLocaleString('de-DE')} Dateien (${fmtBytes(self.unique_bytes)}) nur hier</span>`}</p>
    <div class="row">
      <button id="x-trash" class="danger" ${isRoot || state.job ? 'disabled' : ''}>In den Papierkorb</button>
      <button id="x-move" ${isRoot || state.job ? 'disabled' : ''}>Verschieben nach …</button>
      <button id="x-prot">${(state.settings.protect || []).includes(self.path) ? 'Schutz aufheben' : 'Als Hauptbestand schützen'}</button>
    </div>
    <p class="good hidden" id="x-protnote"></p>
    <div id="x-info"><p class="muted">Suche, wo der Inhalt sonst noch liegt …${self.count > 100000 ? ' (großer Ordner, das dauert einige Sekunden)' : ''}</p></div>
  </div>`;
  $('#x-trash').onclick = async () => {
    const ok = await confirmBox('In den Papierkorb verschieben?',
      self.unique ? `${self.path}: ${self.unique.toLocaleString('de-DE')} Dateien (${fmtBytes(self.unique_bytes)}) gibt es nur in diesem Ordner. Sie landen mit im Papierkorb (wiederherstellbar).`
        : `${self.path} (${fmtBytes(self.bytes)}) – alles darin gibt es auch anderswo. Der Ordner wird in „_twintree_Papierkorb“ verschoben und lässt sich wiederherstellen.`,
      'In den Papierkorb');
    if (ok) await act(async () => { await api('/api/x/trash', { path: self.path }); await refresh(); });
  };
  $('#x-move').onclick = () => xMove(self);
  $('#x-prot').onclick = () => setProtect(self.path, !(state.settings.protect || []).includes(self.path));
  try {
    const r = await api('/api/x/info?path=' + encodeURIComponent(xv.sel));
    if (req !== xv.req) return;
    if (r.protected || r.holds_protected) {
      const pn = $('#x-protnote');
      pn.textContent = r.protected ? '🛡 Gehört zum geschützten Hauptbestand.' : '🛡 Enthält einen geschützten Ordner.';
      pn.classList.remove('hidden');
      $('#x-trash').disabled = true;
      $('#x-move').disabled = true;
    }
    const parts = [];
    const n = r.considered || 0;
    if (r.same.length) parts.push(`<h3>Gleicher Inhalt (${r.same.length})</h3><div class="xlist">${r.same.map((e) =>
      relRow(e, `<span class="badge ${e.kind === 'identisch' ? 'b-ident' : 'b-content'}">${h(e.kind)}</span> `)).join('')}</div>`);
    if (r.contained_in.length) parts.push(`<h3>Steckt komplett in (${r.contained_in.length})</h3><div class="xlist">${r.contained_in.map((e) =>
      relRow(e, `macht ${Math.round(100 * e.shared / Math.max(1, e.count))} % davon aus · `)).join('')}</div>`);
    if (r.similar.length) parts.push(`<h3>Überschneidet sich mit</h3><p class="muted">„a % von hier“: so viel dieses Ordners liegt dort; „b % von dort“: so viel des anderen ist von hier.</p>
      <div class="xlist">${r.similar.map((e) => relRow(e,
        `${Math.round(100 * e.shared / Math.max(1, n))} % von hier · ${Math.round(100 * e.shared / Math.max(1, e.count))} % von dort · `)).join('')}</div>`);
    if (r.same_name.length) parts.push(`<h3>Gleicher Name (${r.same_name.length})</h3><div class="xlist">${r.same_name.map((e) =>
      relRow(e, e.kind ? '<span class="badge b-content">gleicher Inhalt</span> ' : '')).join('')}</div>`);
    if (r.only_here.length) parts.push(`<details><summary>Nur hier vorhanden (${self.unique.toLocaleString('de-DE')}${self.unique > r.only_here.length ? ', die ersten ' + r.only_here.length : ''})</summary>
      <ul>${r.only_here.map((f) => `<li>${h(f.rel)} <span class="muted">(${fmtBytes(f.size)})</span></li>`).join('')}</ul></details>`);
    if (!parts.length) parts.push('<p class="muted">Kein anderer Ordner enthält Dateien von hier.</p>');
    $('#x-info').innerHTML = parts.join('');
    wireGo($('#x-info'));
  } catch (e) {
    if (req === xv.req) $('#x-info').innerHTML = `<p class="bad">${h(e.message)}</p>`;
  }
}

function xMove(self) {
  const d = $('#move');
  const sep = self.path.includes('\\') ? '\\' : '/';
  const crumbs = (xv.cache.get(self.path) || {}).crumbs || [];
  const root = crumbs.length ? crumbs[0].path : '';
  const name = self.path.split(sep).pop();
  $('#mv-src').textContent = self.path;
  $('#mv-dest').value = root ? root.replace(/[\\/]$/, '') + sep + '_Sammlung' + sep + name : self.path;
  d.returnValue = '';
  d.showModal();
  d.addEventListener('close', () => {
    if (d.returnValue !== 'ok') return;
    act(async () => { await api('/api/x/move', { path: self.path, dest: $('#mv-dest').value }); await refresh(); });
  }, { once: true });
}

// After a move or clean-up the tree changed: reload what is open.
function xInvalidate() {
  xv.cache.clear();
  if (tab === 'explore') renderExplore();
}

// ---------- "Ausmisten": what can go ----------

const cv = { filter: '', limit: 100, sel: new Set(), data: null };

async function renderClean(reload) {
  const el = $('#tab-clean');
  if (!state || !state.has_index) { el.innerHTML = '<p class="empty">Noch kein Scan. Starte ihn unter „Start“.</p>'; return; }
  if (!cv.data || reload) {
    el.innerHTML = '<p class="empty">Rechne … (bei großen Scans einige Sekunden)</p>';
    try { cv.data = await api('/api/clean'); } catch (e) { el.innerHTML = `<p class="bad">${h(e.message)}</p>`; return; }
    const have = new Set(cv.data.removable.map((r) => r.path));
    for (const p of [...cv.sel]) if (!have.has(p)) cv.sel.delete(p);
  }
  const d = cv.data;
  const q = cv.filter.toLowerCase();
  const list = d.removable.filter((r) => !q || r.path.toLowerCase().includes(q));
  const selBytes = d.removable.filter((r) => cv.sel.has(r.path)).reduce((s, r) => s + r.bytes, 0);
  const goLink = (p) => `<a class="path" data-go="${h(p)}">${h(p)}</a>`;
  el.innerHTML = `
    <h2>Ausmisten</h2>
    <p class="muted">Hilft dir, schnell zu sehen, was weg kann. Alles hier beruht auf dem Inhalt der Dateien, nicht auf
      Namen oder Datum.</p>

    <div class="card">
      <h3>Hauptbestand (geschützt)</h3>
      <p class="muted">Ordner, die sicher bleiben. Nichts darin wird zum Löschen vorgeschlagen oder verschoben; die Liste
        unten behält dann bevorzugt die Kopie im Hauptbestand. Schützen: unter „Durchsuchen“ den Ordner anklicken.</p>
      ${d.protected.length ? `<div class="xlist">${d.protected.map((e) => `<div>${dirDot(e)}${goLink(e.path)}
        <span class="muted">${fmtBytes(e.bytes)}</span><button class="small" data-unprot="${h(e.path)}">Schutz aufheben</button></div>`).join('')}</div>`
        : '<p>Noch kein Ordner geschützt.</p>'}
      ${d.protect_missing.length ? `<p class="warn">Nicht mehr im Scan (verschoben?): ${d.protect_missing.map(h).join(', ')}</p>` : ''}
    </div>

    <div class="card">
      <h3>Sicher löschbar: ${d.removable_count.toLocaleString('de-DE')} Ordner · ${fmtBytes(d.removable_bytes)}</h3>
      <p class="muted">Jede Datei in diesen Ordnern gibt es noch mindestens einmal woanders – auch wenn du <b>alle</b>
        zusammen löschst. Von mehreren gleichen Kopien bleibt immer eine stehen (bevorzugt im Hauptbestand, sonst die,
        deren Pfad am wenigsten nach Kopie/Sicherung aussieht). Vor dem Verschieben prüft twintree das noch einmal.</p>
      ${d.removable.length ? `
      <div class="toolbar">
        <input type="search" id="c-filter" placeholder="Nach Pfad filtern …" value="${h(cv.filter)}">
        <button id="c-all">${list.length === d.removable.length ? 'Alle' : 'Gefilterte'} auswählen (${list.length})</button>
        <button id="c-none" ${cv.sel.size ? '' : 'disabled'}>Auswahl leeren</button>
        <button class="primary" id="c-trash" ${cv.sel.size && !state.job ? '' : 'disabled'}>${cv.sel.size} Ordner (${fmtBytes(selBytes)}) in den Papierkorb</button>
      </div>
      <div class="xlist">${list.slice(0, cv.limit).map((r) => `<div>
        <input type="checkbox" data-sel="${h(r.path)}" ${cv.sel.has(r.path) ? 'checked' : ''} aria-label="auswählen">
        ${goLink(r.path)}<span class="big-n">${fmtBytes(r.bytes)}</span>
        <span class="muted" style="flex-basis:100%">${r.count.toLocaleString('de-DE')} Dateien${r.kept_in ? ' · Kopie bleibt z. B. in ' + goLink(r.kept_in) : ''}</span></div>`).join('')}</div>
      ${list.length > cv.limit ? `<div class="row"><button id="c-more">Weitere anzeigen (${list.length - cv.limit})</button></div>` : ''}`
      : '<p>Nichts, was komplett woanders liegt.</p>'}
    </div>

    ${d.missing ? `<div class="card">
      <h3>Fehlt im Hauptbestand: ${d.missing_files.toLocaleString('de-DE')} Dateien · ${fmtBytes(d.missing_bytes)}</h3>
      <p class="muted">Diese Inhalte gibt es außerhalb des Hauptbestands, aber nicht darin. Bevor du den Rest löschst,
        gehören sie in den Hauptbestand (verschieben unter „Durchsuchen“). Ordner mit den meisten fehlenden Daten zuerst;
        liegt eine Datei mehrfach außerhalb, zählt sie bei jedem Ordner.</p>
      <div class="xlist">${d.missing.map((m) => `<div>${goLink(m.path)}<span class="muted">${m.files.toLocaleString('de-DE')} Dateien · ${fmtBytes(m.bytes)}</span></div>`).join('')}</div>
    </div>` : ''}

    <div class="card">
      <h3>Platz nach Dateityp</h3>
      <p class="muted">„Davon doppelt“: so viel würde frei, wenn jeder Inhalt nur einmal vorhanden wäre.</p>
      <table class="tbl"><thead><tr><th>Typ</th><th>Dateien</th><th>Größe</th><th>davon doppelt</th></tr></thead><tbody>
      ${d.types.map((t) => `<tr><td>${h(t.ext)}</td><td>${t.files.toLocaleString('de-DE')}</td><td>${fmtBytes(t.bytes)}</td>
        <td>${fmtBytes(t.redundant)} <span class="muted">(${t.bytes ? Math.round(100 * t.redundant / t.bytes) : 0} %)</span></td></tr>`).join('')}
      </tbody></table>
    </div>`;

  for (const a of el.querySelectorAll('[data-go]')) a.onclick = () => { showTab('explore'); xReveal(a.dataset.go); };
  for (const b of el.querySelectorAll('[data-unprot]')) b.onclick = () => setProtect(b.dataset.unprot, false);
  for (const c of el.querySelectorAll('[data-sel]')) c.onchange = () => {
    if (c.checked) cv.sel.add(c.dataset.sel); else cv.sel.delete(c.dataset.sel);
    renderClean();
  };
  const f = $('#c-filter');
  if (f) f.oninput = () => { cv.filter = f.value; cv.limit = 100; renderClean(); $('#c-filter').focus(); };
  const all = $('#c-all');
  if (all) all.onclick = () => { for (const r of list) cv.sel.add(r.path); renderClean(); };
  const none = $('#c-none');
  if (none) none.onclick = () => { cv.sel.clear(); renderClean(); };
  const more = $('#c-more');
  if (more) more.onclick = () => { cv.limit += 200; renderClean(); };
  const tr = $('#c-trash');
  if (tr) tr.onclick = async () => {
    const ok = await confirmBox('In den Papierkorb verschieben?',
      `${cv.sel.size} Ordner (${fmtBytes(selBytes)}) kommen in „_twintree_Papierkorb“. Von jeder Datei darin bleibt mindestens eine Kopie woanders. Wiederherstellen geht unter „Papierkorb“.`,
      'Verschieben');
    if (!ok) return;
    await act(async () => {
      await api('/api/clean/trash', { paths: [...cv.sel] });
      cv.sel.clear();
      await refresh();
    });
  };
}

async function setProtect(path, on) {
  await act(async () => {
    state.settings = await api('/api/protect', { path, on });
    cv.data = null;
    notice(on ? path + ' ist jetzt geschützt.' : 'Schutz aufgehoben: ' + path);
    if (tab === 'clean') await renderClean(true);
    if (tab === 'explore') xDetail();
  });
}

// ---------- copies ----------

function renderCopies() {
  const el = $('#tab-copies');
  if (!results) { el.innerHTML = '<p class="empty">Lade …</p>'; return; }
  if (!state.has_index) { el.innerHTML = '<p class="empty">Noch kein Scan. Starte ihn unter „Start“.</p>'; return; }
  const q = view.groupFilter.toLowerCase();
  const all = results.groups;
  const list = all.filter((g) => (!q || g.key.toLowerCase().includes(q)) && (!view.onlyOpen || !g.keep));
  const open = all.filter((g) => !g.keep).length;
  el.innerHTML = `
    <h2>Kopien</h2>
    <p class="muted">Ordner, die vollständig gleich sind. Wähle je Gruppe, welcher bleibt; die anderen kommen beim
      Aufräumen in den Papierkorb. Sortiert nach Platz, der frei würde.</p>
    <div class="toolbar">
      <input type="search" id="g-filter" placeholder="Nach Pfad filtern …" value="${h(view.groupFilter)}">
      <label class="check"><input type="checkbox" id="g-open" ${view.onlyOpen ? 'checked' : ''}> nur offene</label>
      <button id="g-suggest" ${open ? '' : 'disabled'}>Vorschläge für ${open} offene übernehmen</button>
    </div>
    <div id="g-list">${list.length ? '' : '<p class="empty">Keine Gruppen.</p>'}</div>
    ${list.length > view.groupLimit ? `<div class="row"><button id="g-more">Weitere anzeigen (${list.length - view.groupLimit})</button></div>` : ''}`;
  const box = $('#g-list');
  for (const g of list.slice(0, view.groupLimit)) box.appendChild(groupCard(g));
  const f = $('#g-filter');
  f.oninput = () => { view.groupFilter = f.value; view.groupLimit = 50; renderCopies(); $('#g-filter').focus(); };
  $('#g-open').onchange = (e) => { view.onlyOpen = e.target.checked; renderCopies(); };
  $('#g-suggest').onclick = () => act(async () => {
    const ok = await confirmBox('Vorschläge übernehmen',
      `Für ${open} offene Gruppen wird jeweils der vorgeschlagene Ordner behalten (der, dessen Name am wenigsten nach Kopie oder Backup aussieht). Du kannst danach jede Auswahl noch ändern.`,
      'Übernehmen');
    if (!ok) return;
    await api('/api/suggest', {});
    await loadResults();
    await refresh();
  });
  const more = $('#g-more');
  if (more) more.onclick = () => { view.groupLimit += 100; renderCopies(); };
}

function groupCard(g) {
  const div = document.createElement('div');
  div.className = 'card';
  const name = 'g' + Math.random().toString(36).slice(2);
  div.innerHTML = `
    <div class="head">
      <span class="badge ${g.kind === 'identisch' ? 'b-ident' : 'b-content'}">${h(g.kind)}</span>
      <span class="big-n">${g.folders.length} × ${h(g.bytes)}</span>
      <span class="muted">${g.count.toLocaleString('de-DE')} Dateien je Kopie · ${h(g.reclaim)} frei</span>
      ${g.keep ? '<span class="badge b-done">entschieden</span>' : ''}
    </div>
    <div>${g.folders.map((f) => {
      const cls = !g.keep ? '' : f.path === g.keep ? 'keep' : 'drop';
      const tag = !g.keep ? (f.suggest ? '<span class="tag sug">Vorschlag</span>' : '')
        : f.path === g.keep ? '<span class="tag keep">behalten</span>' : '<span class="tag drop">→ Papierkorb</span>';
      return `<label class="choice ${cls}"><input type="radio" name="${name}" value="${h(f.path)}" ${f.path === g.keep ? 'checked' : ''}>
        <span class="path">${h(f.path)}</span>${tag}</label>`;
    }).join('')}</div>
    ${g.kind !== 'identisch' ? '<p class="muted">Gleiche Dateien, aber umbenannt oder anders einsortiert.</p>' : ''}
    ${g.keep ? '<div class="row"><button class="small" data-reset>Auswahl zurücksetzen</button></div>' : ''}`;
  for (const r of div.querySelectorAll('input[type=radio]')) {
    r.onchange = () => decideGroup(g, r.value, div);
  }
  const reset = div.querySelector('[data-reset]');
  if (reset) reset.onclick = () => decideGroup(g, '', div);
  return div;
}

async function decideGroup(g, keep, div) {
  await act(async () => {
    await api('/api/decide', { kind: 'group', key: g.key, value: keep });
    g.keep = keep;
    div.replaceWith(groupCard(g));
    refresh();
  });
}

// ---------- versions ----------

function verdict(p) {
  if (p.a_contains_b && p.b_contains_a) return 'Gleicher Inhalt, nur anders angeordnet.';
  if (p.b_contains_a) return 'B enthält alles aus A (und mehr) – A ist vermutlich der ältere Stand und kann weg.';
  if (p.a_contains_b) return 'A enthält alles aus B (und mehr) – B ist vermutlich der ältere Stand und kann weg.';
  if (p.changed) return `Beide Seiten haben eigene Änderungen (${p.changed} Dateien mit gleichem Namen, aber anderem Inhalt) – vor dem Entfernen zusammenführen.`;
  return 'Beide Seiten haben eigene Dateien – vor dem Entfernen zusammenführen.';
}

function renderVersions() {
  const el = $('#tab-versions');
  if (!results) { el.innerHTML = '<p class="empty">Lade …</p>'; return; }
  if (!state.has_index) { el.innerHTML = '<p class="empty">Noch kein Scan. Starte ihn unter „Start“.</p>'; return; }
  const q = view.pairFilter.toLowerCase();
  const list = results.pairs.filter((p) => !q || (p.a + p.b).toLowerCase().includes(q));
  el.innerHTML = `
    <h2>Versionen</h2>
    <p class="muted">Ordnerpaare mit großer Überschneidung, aber nicht gleich: meist zwei Stände desselben Ordners.
      „Älter“ ergibt sich nur aus dem Inhalt, nicht aus dem Datum.</p>
    <div class="toolbar"><input type="search" id="p-filter" placeholder="Nach Pfad filtern …" value="${h(view.pairFilter)}"></div>
    <div id="p-list">${list.length ? '' : '<p class="empty">Keine ähnlichen Ordner.</p>'}</div>
    ${list.length > view.pairLimit ? `<div class="row"><button id="p-more">Weitere anzeigen (${list.length - view.pairLimit})</button></div>` : ''}`;
  const box = $('#p-list');
  for (const p of list.slice(0, view.pairLimit)) box.appendChild(pairCard(p));
  const f = $('#p-filter');
  f.oninput = () => { view.pairFilter = f.value; view.pairLimit = 30; renderVersions(); $('#p-filter').focus(); };
  const more = $('#p-more');
  if (more) more.onclick = () => { view.pairLimit += 50; renderVersions(); };
}

function pairCard(p) {
  const div = document.createElement('div');
  div.className = 'card';
  const dec = p.decision || '';
  div.innerHTML = `
    <div class="head">
      <span class="badge b-sim">${p.similarity} % ähnlich</span>
      <span class="big-n">${h(p.shared)} gemeinsam</span>
      <span class="muted">${p.same} unverändert · ${p.changed} geändert · ${p.only_a} nur in A · ${p.only_b} nur in B${p.moved ? ` · ${p.moved} verschoben` : ''}</span>
    </div>
    <div class="ab">
      <b>A</b><span><span class="path">${h(p.a)}</span> <span class="muted">· ${p.count_a.toLocaleString('de-DE')} Dateien, ${h(p.size_a)}</span>
        ${dec === 'removeA' ? '<span class="tag drop">→ Papierkorb</span>' : dec === 'removeB' ? '<span class="tag keep">behalten</span>' : ''}</span>
      <b>B</b><span><span class="path">${h(p.b)}</span> <span class="muted">· ${p.count_b.toLocaleString('de-DE')} Dateien, ${h(p.size_b)}</span>
        ${dec === 'removeB' ? '<span class="tag drop">→ Papierkorb</span>' : dec === 'removeA' ? '<span class="tag keep">behalten</span>' : ''}</span>
    </div>
    <p>${h(verdict(p))}</p>
    <div class="row">
      <div class="seg">
        <button data-d="" class="${dec === '' ? 'on' : ''}">Beide behalten</button>
        <button data-d="removeA" class="${dec === 'removeA' ? 'on' : ''}">A entfernen</button>
        <button data-d="removeB" class="${dec === 'removeB' ? 'on' : ''}">B entfernen</button>
      </div>
      <button class="small" data-diff>Unterschiede anzeigen</button>
    </div>
    <div data-diffbox></div>`;
  for (const b of div.querySelectorAll('[data-d]')) {
    b.onclick = async () => {
      const d = b.dataset.d;
      const lost = d === 'removeA' ? p.only_a + p.changed : d === 'removeB' ? p.only_b + p.changed : 0;
      if (lost) {
        const side = d === 'removeA' ? 'A' : 'B';
        const ok = await confirmBox(`${side} entfernen?`,
          `${lost} Dateien gibt es nur in ${side} (oder dort mit anderem Inhalt). Sie kommen mit in den Papierkorb. Besser vorher die fehlenden Dateien in den anderen Ordner kopieren.`,
          'Trotzdem auswählen');
        if (!ok) return;
      }
      await act(async () => {
        await api('/api/decide', { kind: 'pair', key: p.key, value: d });
        p.decision = d;
        div.replaceWith(pairCard(p));
        refresh();
      });
    };
  }
  div.querySelector('[data-diff]').onclick = (e) => act(async () => {
    e.target.disabled = true;
    const d = await api('/api/pair?i=' + p.i);
    const list = (title, items) => items.length
      ? `<details><summary>${h(title)} (${items.length})</summary><ul>${items.map((x) => `<li>${h(x)}</li>`).join('')}</ul></details>` : '';
    div.querySelector('[data-diffbox]').innerHTML =
      list('Gleicher Name, anderer Inhalt', d.changed) + list('Nur in A', d.only_a) +
      list('Nur in B', d.only_b) + list('Verschoben oder umbenannt', d.moved) ||
      '<p class="muted">Keine Unterschiede auf Dateiebene.</p>';
  });
  return div;
}

// ---------- clean-up ----------

async function renderCleanup(showResults) {
  const el = $('#tab-cleanup');
  if (!state || !state.has_index) { el.innerHTML = '<p class="empty">Noch kein Scan. Starte ihn unter „Start“.</p>'; return; }
  let plan;
  try { plan = await api('/api/plan'); } catch (e) { notice(e.message, true); return; }
  const doable = plan.filter((p) => !p.conflict);
  const skipped = plan.filter((p) => p.conflict);
  const bytes = doable.reduce((s, p) => s + p.bytes, 0);
  const res = showResults ? await api('/api/apply').catch(() => []) : [];
  el.innerHTML = `
    <h2>Aufräumen</h2>
    <p class="muted">Die Ordner, die du nicht behalten willst, werden in einen Ordner <code>_twintree_Papierkorb</code>
      auf derselben Freigabe verschoben. Das geht sofort, kopiert nichts und lässt sich unter „Papierkorb“ rückgängig
      machen. Vorher wird jeder Ordner noch einmal geprüft.</p>
    ${res.length ? `<div class="card"><h3>Ergebnis</h3>${res.map((r) => `<p><span class="${r.ok ? 'good' : 'bad'}">${r.ok ? '✓' : '✗'}</span>
      <span class="path">${h(r.path)}</span>${r.error ? ` <span class="bad">– ${h(r.error)}</span>` : ''}</p>`).join('')}</div>` : ''}
    ${doable.length ? `
      <div class="card">
        <div class="row"><h3 style="flex:1">${doable.length} Ordner · ${fmtBytes(bytes)}</h3>
          <button class="primary" id="apply" ${state.job ? 'disabled' : ''}>In den Papierkorb verschieben</button></div>
        <label class="check"><input type="checkbox" id="c-verify" ${state.settings.verify_content ? 'checked' : ''}>
          <span>Inhalt vorher komplett prüfen <span class="muted">(langsamer, liest beide Kopien ganz)</span></span></label>
        ${doable.map(planRow).join('')}
      </div>` : skipped.length
      ? '<p class="empty">Die Auswahl kann gerade nicht verschoben werden – die Gründe stehen unten.</p>'
      : '<p class="empty">Nichts ausgewählt. Wähle unter „Kopien“ oder „Versionen“, was bleiben soll.</p>'}
    ${skipped.length ? `<div class="card"><h3>Wird nicht verschoben (${skipped.length})</h3>${skipped.map(planRow).join('')}</div>` : ''}`;
  const verify = $('#c-verify');
  if (verify) verify.onchange = () => act(async () => {
    state.settings = await api('/api/settings', { ...state.settings, verify_content: verify.checked });
  });
  const btn = $('#apply');
  if (btn) btn.onclick = async () => {
    const ok = await confirmBox('In den Papierkorb verschieben?',
      `${doable.length} Ordner (${fmtBytes(bytes)}) werden in „_twintree_Papierkorb“ verschoben. Gelöscht wird nichts – das geht erst im Papierkorb.`,
      'Verschieben');
    if (!ok) return;
    await act(async () => {
      await api('/api/apply', {});
      await refresh();
    });
  };
}

function planRow(p) {
  return `<div class="plan-item ${p.conflict ? 'conflict' : ''}">
    <span class="path">${h(p.path)}</span><span class="big-n">${fmtBytes(p.bytes)}</span>
    <span class="muted">${h(p.reason)} · bleibt: <span class="path">${h(p.keep)}</span></span><span></span>
    ${p.warning ? `<span class="warn">⚠︎ ${h(p.warning)}</span><span></span>` : ''}
    ${p.conflict ? `<span class="muted">${h(p.conflict)}</span><span></span>` : ''}
  </div>`;
}

function fmtBytes(n) {
  const u = ['B', 'KB', 'MB', 'GB', 'TB'];
  let i = 0;
  while (n >= 1024 && i < u.length - 1) { n /= 1024; i++; }
  return (i ? n.toFixed(1).replace('.', ',') : n) + ' ' + u[i];
}

// ---------- trash ----------

async function renderTrash() {
  const el = $('#tab-trash');
  let items;
  try { items = await api('/api/trash'); } catch (e) { notice(e.message, true); return; }
  const total = items.reduce((s, e) => s + e.bytes, 0);
  el.innerHTML = `
    <h2>Papierkorb</h2>
    <p class="muted">Von twintree verschobene Ordner. „Wiederherstellen“ schiebt sie an ihren alten Platz zurück,
      „Endgültig löschen“ gibt den Speicher frei.</p>
    ${items.length ? `
      <div class="row"><span style="flex:1" class="big-n">${items.length} Ordner · ${fmtBytes(total)}</span>
        <button class="danger" id="t-all">Alle endgültig löschen</button></div>
      ${items.map((e, i) => `<div class="card">
        <div class="path">${h(e.original)}</div>
        <p class="muted">${fmtBytes(e.bytes)} · ${e.count.toLocaleString('de-DE')} Dateien · verschoben am
          ${h(new Date(e.moved).toLocaleString('de-DE'))}${e.keep ? ` · Kopie bleibt in <span class="path">${h(e.keep)}</span>` : ''}</p>
        <p class="muted">Liegt jetzt in <span class="path">${h(e.trash)}</span></p>
        <div class="row"><button data-restore="${i}">Wiederherstellen</button>
          <button class="danger" data-purge="${i}">Endgültig löschen</button></div>
      </div>`).join('')}` : '<p class="empty">Der Papierkorb ist leer.</p>'}`;
  const run = (action, ids, title, text, label) => async () => {
    if (title && !(await confirmBox(title, text, label))) return;
    await act(async () => {
      await api('/api/trash', { action, ids });
      notice(action === 'restore' ? 'Wiederhergestellt.' : 'Endgültig gelöscht.');
    });
    await renderTrash();
    await loadResults();
    await refresh();
  };
  for (const b of el.querySelectorAll('[data-restore]')) {
    b.onclick = run('restore', [items[b.dataset.restore].id]);
  }
  for (const b of el.querySelectorAll('[data-purge]')) {
    const e = items[b.dataset.purge];
    b.onclick = run('purge', [e.id], 'Endgültig löschen?',
      `${e.original} (${fmtBytes(e.bytes)}) wird gelöscht und kann nicht wiederhergestellt werden.`, 'Löschen');
  }
  const all = $('#t-all');
  if (all) all.onclick = run('purge', items.map((e) => e.id), 'Alles endgültig löschen?',
    `${items.length} Ordner (${fmtBytes(total)}) werden gelöscht und können nicht wiederhergestellt werden.`, 'Alles löschen');
}

// ---------- footer ----------

$('#exp-html').href = '/export/twintree-bericht.html?t=' + encodeURIComponent(token);
$('#exp-csv').href = '/export/twintree-liste.csv?t=' + encodeURIComponent(token);
$('#cancel').onclick = () => act(() => api('/api/cancel', {}));
$('#quit').onclick = async () => {
  const running = state && state.job;
  const ok = await confirmBox('twintree beenden?',
    running ? 'Der laufende Vorgang wird abgebrochen. Ein Scan macht beim nächsten Start dort weiter.'
      : 'Deine Auswahl und der Scan bleiben gespeichert.', 'Beenden');
  if (!ok) return;
  await api('/api/quit', {}).catch(() => {});
  document.body.innerHTML = '<main><p class="empty">twintree wurde beendet. Du kannst dieses Fenster schließen.</p></main>';
};

// ---------- start ----------

(async () => {
  await refresh();
  renderStart(true);
  if (state && state.has_index) await loadResults().catch(() => {});
  poll();
})();
