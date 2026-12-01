// db-work dashboard: Connections, Activity and "Use with an agent", plus the details panel, Add/Edit and Import dialogs.
const $ = (s) => document.querySelector(s);
const root = document.documentElement;

// ---------- helpers ----------
function el(tag, cls, text) { const e = document.createElement(tag); if (cls) e.className = cls; if (text != null) e.textContent = text; return e; }
function sv(tag, attrs) { const e = document.createElementNS('http://www.w3.org/2000/svg', tag); for (const k in attrs) e.setAttribute(k, attrs[k]); return e; }
const fmtMs = (ms) => ms == null ? '—' : ms >= 1000 ? (ms / 1000).toFixed(ms >= 10000 ? 0 : 1) + ' s' : Math.round(ms) + ' ms';
const fmtN = (n) => n == null ? '—' : n >= 10000 ? (n / 1000).toFixed(1).replace(/\.0$/, '') + 'K' : Math.round(n).toLocaleString('en-US');
const agoMs = (t) => { const m = (Date.now() - t) / 60000; return m < 1 ? 'just now' : m < 60 ? Math.round(m) + 'm ago' : m < 1440 ? Math.round(m / 60) + 'h ago' : Math.round(m / 1440) + 'd ago'; };
function toast(msg) { const t = $('#toast'); t.textContent = msg; t.hidden = false; clearTimeout(toast.h); toast.h = setTimeout(() => (t.hidden = true), 3500); }
function banner(msg) { const b = $('#banner'); b.textContent = msg || ''; b.hidden = !msg; }

// Calls the db-work service and throws a readable error.
async function api(route, data) {
  const reply = await fetch('/api/' + route, data === undefined ? {} : { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(data) });
  const value = await reply.json().catch(() => ({}));
  if (!reply.ok || value.ok === false) { const err = Error(value.error?.message || 'Request failed.'); err.code = value.error?.code; throw err; }
  return value;
}

function statusIcon(state) {
  if (state === 'checking') return el('div', 'spin');
  if (state === 'queued') return el('div', 'queued');
  const s = sv('svg', { width: 16, height: 16, viewBox: '0 0 16 16', 'aria-hidden': 'true' }); s.style.flex = 'none';
  if (state === 'ok') s.append(sv('circle', { cx: 8, cy: 8, r: 7, fill: 'var(--good)' }), sv('path', { d: 'M4.8 8.2l2.1 2.1 4.3-4.5', stroke: '#fff', 'stroke-width': 1.8, fill: 'none', 'stroke-linecap': 'round', 'stroke-linejoin': 'round' }));
  else if (state === 'warn') s.append(sv('path', { d: 'M8 1.5l7 12.5H1z', fill: 'var(--warning)' }), sv('path', { d: 'M8 6v3.6M8 11.6v.1', stroke: '#0b0b0b', 'stroke-width': 1.7, 'stroke-linecap': 'round' }));
  else if (state === 'failed') s.append(sv('circle', { cx: 8, cy: 8, r: 7, fill: 'var(--critical)' }), sv('path', { d: 'M5.5 5.5l5 5M10.5 5.5l-5 5', stroke: '#fff', 'stroke-width': 1.8, 'stroke-linecap': 'round' }));
  else if (state === 'disabled') s.append(sv('circle', { cx: 8, cy: 8, r: 6.5, fill: 'none', stroke: 'var(--muted)', 'stroke-width': 1.5 }), sv('path', { d: 'M5 8h6', stroke: 'var(--muted)', 'stroke-width': 1.6, 'stroke-linecap': 'round' }));
  else if (state === 'info') s.append(sv('circle', { cx: 8, cy: 8, r: 7, fill: 'none', stroke: 'var(--ink-2)', 'stroke-width': 1.5 }), sv('path', { d: 'M8 7.2v4M8 4.8v.1', stroke: 'var(--ink-2)', 'stroke-width': 1.7, 'stroke-linecap': 'round' }));
  else s.append(sv('circle', { cx: 8, cy: 8, r: 6, fill: 'none', stroke: 'var(--muted)', 'stroke-width': 1.5 }));
  return s;
}

// Logos from Simple Icons 13.21.0 (CC0).
const ENGINE = {
  redis: { name: 'Redis', color: '#FF4438', path: 'M22.71 13.145c-1.66 2.092-3.452 4.483-7.038 4.483-3.203 0-4.397-2.825-4.48-5.12.701 1.484 2.073 2.685 4.214 2.63 4.117-.133 6.94-3.852 6.94-7.239 0-4.05-3.022-6.972-8.268-6.972-3.752 0-8.4 1.428-11.455 3.685C2.59 6.937 3.885 9.958 4.35 9.626c2.648-1.904 4.748-3.13 6.784-3.744C8.12 9.244.886 17.05 0 18.425c.1 1.261 1.66 4.648 2.424 4.648.232 0 .431-.133.664-.365a100.49 100.49 0 0 0 5.54-6.765c.222 3.104 1.748 6.898 6.014 6.898 3.819 0 7.604-2.756 9.33-8.965.2-.764-.73-1.361-1.261-.73zm-4.349-5.013c0 1.959-1.926 2.922-3.685 2.922-.941 0-1.664-.247-2.235-.568 1.051-1.592 2.092-3.225 3.21-4.973 1.972.334 2.71 1.43 2.71 2.619z' },
  mongo: { name: 'MongoDB', color: '#47A248', path: 'M17.193 9.555c-1.264-5.58-4.252-7.414-4.573-8.115-.28-.394-.53-.954-.735-1.44-.036.495-.055.685-.523 1.184-.723.566-4.438 3.682-4.74 10.02-.282 5.912 4.27 9.435 4.888 9.884l.07.05A73.49 73.49 0 0111.91 24h.481c.114-1.032.284-2.056.51-3.07.417-.296.604-.463.85-.693a11.342 11.342 0 003.639-8.464c.01-.814-.103-1.662-.197-2.218zm-5.336 8.195s0-8.291.275-8.29c.213 0 .49 10.695.49 10.695-.381-.045-.765-1.76-.765-2.405z' },
  postgres: { name: 'PostgreSQL', color: '#4169E1', path: 'M23.5594 14.7228a.5269.5269 0 0 0-.0563-.1191c-.139-.2632-.4768-.3418-1.0074-.2321-1.6533.3411-2.2935.1312-2.5256-.0191 1.342-2.0482 2.445-4.522 3.0411-6.8297.2714-1.0507.7982-3.5237.1222-4.7316a1.5641 1.5641 0 0 0-.1509-.235C21.6931.9086 19.8007.0248 17.5099.0005c-1.4947-.0158-2.7705.3461-3.1161.4794a9.449 9.449 0 0 0-.5159-.0816 8.044 8.044 0 0 0-1.3114-.1278c-1.1822-.0184-2.2038.2642-3.0498.8406-.8573-.3211-4.7888-1.645-7.2219.0788C.9359 2.1526.3086 3.8733.4302 6.3043c.0409.818.5069 3.334 1.2423 5.7436.4598 1.5065.9387 2.7019 1.4334 3.582.553.9942 1.1259 1.5933 1.7143 1.7895.4474.1491 1.1327.1441 1.8581-.7279.8012-.9635 1.5903-1.8258 1.9446-2.2069.4351.2355.9064.3625 1.39.3772a.0569.0569 0 0 0 .0004.0041 11.0312 11.0312 0 0 0-.2472.3054c-.3389.4302-.4094.5197-1.5002.7443-.3102.064-1.1344.2339-1.1464.8115-.0025.1224.0329.2309.0919.3268.2269.4231.9216.6097 1.015.6331 1.3345.3335 2.5044.092 3.3714-.6787-.017 2.231.0775 4.4174.3454 5.0874.2212.5529.7618 1.9045 2.4692 1.9043.2505 0 .5263-.0291.8296-.0941 1.7819-.3821 2.5557-1.1696 2.855-2.9059.1503-.8707.4016-2.8753.5388-4.1012.0169-.0703.0357-.1207.057-.1362.0007-.0005.0697-.0471.4272.0307a.3673.3673 0 0 0 .0443.0068l.2539.0223.0149.001c.8468.0384 1.9114-.1426 2.5312-.4308.6438-.2988 1.8057-1.0323 1.5951-1.6698zM2.371 11.8765c-.7435-2.4358-1.1779-4.8851-1.2123-5.5719-.1086-2.1714.4171-3.6829 1.5623-4.4927 1.8367-1.2986 4.8398-.5408 6.108-.13-.0032.0032-.0066.0061-.0098.0094-2.0238 2.044-1.9758 5.536-1.9708 5.7495-.0002.0823.0066.1989.0162.3593.0348.5873.0996 1.6804-.0735 2.9184-.1609 1.1504.1937 2.2764.9728 3.0892.0806.0841.1648.1631.2518.2374-.3468.3714-1.1004 1.1926-1.9025 2.1576-.5677.6825-.9597.5517-1.0886.5087-.3919-.1307-.813-.5871-1.2381-1.3223-.4796-.839-.9635-2.0317-1.4155-3.5126zm6.0072 5.0871c-.1711-.0428-.3271-.1132-.4322-.1772.0889-.0394.2374-.0902.4833-.1409 1.2833-.2641 1.4815-.4506 1.9143-1.0002.0992-.126.2116-.2687.3673-.4426a.3549.3549 0 0 0 .0737-.1298c.1708-.1513.2724-.1099.4369-.0417.156.0646.3078.26.3695.4752.0291.1016.0619.2945-.0452.4444-.9043 1.2658-2.2216 1.2494-3.1676 1.0128zm2.094-3.988-.0525.141c-.133.3566-.2567.6881-.3334 1.003-.6674-.0021-1.3168-.2872-1.8105-.8024-.6279-.6551-.9131-1.5664-.7825-2.5004.1828-1.3079.1153-2.4468.079-3.0586-.005-.0857-.0095-.1607-.0122-.2199.2957-.2621 1.6659-.9962 2.6429-.7724.4459.1022.7176.4057.8305.928.5846 2.7038.0774 3.8307-.3302 4.7363-.084.1866-.1633.3629-.2311.5454zm7.3637 4.5725c-.0169.1768-.0358.376-.0618.5959l-.146.4383a.3547.3547 0 0 0-.0182.1077c-.0059.4747-.054.6489-.115.8693-.0634.2292-.1353.4891-.1794 1.0575-.11 1.4143-.8782 2.2267-2.4172 2.5565-1.5155.3251-1.7843-.4968-2.0212-1.2217a6.5824 6.5824 0 0 0-.0769-.2266c-.2154-.5858-.1911-1.4119-.1574-2.5551.0165-.5612-.0249-1.9013-.3302-2.6462.0044-.2932.0106-.5909.019-.8918a.3529.3529 0 0 0-.0153-.1126 1.4927 1.4927 0 0 0-.0439-.208c-.1226-.4283-.4213-.7866-.7797-.9351-.1424-.059-.4038-.1672-.7178-.0869.067-.276.1831-.5875.309-.9249l.0529-.142c.0595-.16.134-.3257.213-.5012.4265-.9476 1.0106-2.2453.3766-5.1772-.2374-1.0981-1.0304-1.6343-2.2324-1.5098-.7207.0746-1.3799.3654-1.7088.5321a5.6716 5.6716 0 0 0-.1958.1041c.0918-1.1064.4386-3.1741 1.7357-4.4823a4.0306 4.0306 0 0 1 .3033-.276.3532.3532 0 0 0 .1447-.0644c.7524-.5706 1.6945-.8506 2.802-.8325.4091.0067.8017.0339 1.1742.081 1.939.3544 3.2439 1.4468 4.0359 2.3827.8143.9623 1.2552 1.9315 1.4312 2.4543-1.3232-.1346-2.2234.1268-2.6797.779-.9926 1.4189.543 4.1729 1.2811 5.4964.1353.2426.2522.4522.2889.5413.2403.5825.5515.9713.7787 1.2552.0696.087.1372.1714.1885.245-.4008.1155-1.1208.3825-1.0552 1.717-.0123.1563-.0423.4469-.0834.8148-.0461.2077-.0702.4603-.0994.7662zm.8905-1.6211c-.0405-.8316.2691-.9185.5967-1.0105a2.8566 2.8566 0 0 0 .135-.0406 1.202 1.202 0 0 0 .1342.103c.5703.3765 1.5823.4213 3.0068.1344-.2016.1769-.5189.3994-.9533.6011-.4098.1903-1.0957.333-1.7473.3636-.7197.0336-1.0859-.0807-1.1721-.151zm.5695-9.2712c-.0059.3508-.0542.6692-.1054 1.0017-.055.3576-.112.7274-.1264 1.1762-.0142.4368.0404.8909.0932 1.3301.1066.887.216 1.8003-.2075 2.7014a3.5272 3.5272 0 0 1-.1876-.3856c-.0527-.1276-.1669-.3326-.3251-.6162-.6156-1.1041-2.0574-3.6896-1.3193-4.7446.3795-.5427 1.3408-.5661 2.1781-.463zm.2284 7.0137a12.3762 12.3762 0 0 0-.0853-.1074l-.0355-.0444c.7262-1.1995.5842-2.3862.4578-3.4385-.0519-.4318-.1009-.8396-.0885-1.2226.0129-.4061.0666-.7543.1185-1.0911.0639-.415.1288-.8443.1109-1.3505.0134-.0531.0188-.1158.0118-.1902-.0457-.4855-.5999-1.938-1.7294-3.253-.6076-.7073-1.4896-1.4972-2.6889-2.0395.5251-.1066 1.2328-.2035 2.0244-.1859 2.0515.0456 3.6746.8135 4.8242 2.2824a.908.908 0 0 1 .0667.1002c.7231 1.3556-.2762 6.2751-2.9867 10.5405zm-8.8166-6.1162c-.025.1794-.3089.4225-.6211.4225a.5821.5821 0 0 1-.0809-.0056c-.1873-.026-.3765-.144-.5059-.3156-.0458-.0605-.1203-.178-.1055-.2844.0055-.0401.0261-.0985.0925-.1488.1182-.0894.3518-.1226.6096-.0867.3163.0441.6426.1938.6113.4186zm7.9305-.4114c.0111.0792-.049.201-.1531.3102-.0683.0717-.212.1961-.4079.2232a.5456.5456 0 0 1-.075.0052c-.2935 0-.5414-.2344-.5607-.3717-.024-.1765.2641-.3106.5611-.352.297-.0414.6111.0088.6356.1851z' },
};
function engineIcon(engine, size = 16) {
  const e = ENGINE[engine]; const s = sv('svg', { width: size, height: size, viewBox: '0 0 24 24', role: 'img', 'aria-label': e?.name ?? engine, class: 'engine-logo' });
  if (e) { const t = sv('title', {}); t.textContent = e.name; s.append(t, sv('path', { d: e.path, fill: e.color })); }
  return s;
}
const STATE_LABEL = { ok: 'Connected', warn: 'Connected with warnings', failed: 'Failed', untested: 'Not tested', checking: 'Checking', queued: 'Queued', disabled: 'Disabled' };
const checkState = (engine, check) => check.privileged || (engine === 'redis' && check.warnings?.length) ? 'warn' : 'ok';
const databaseLabel = (engine) => engine === 'redis' ? 'Database index' : 'Database';
function checkFields(engine, check) {
  if (engine !== 'redis') return [['Roles', (check.roles ?? []).join(', '), true], ['Read-only session', check.read_only, true]];
  const acl = {
    write_or_admin: 'Write or administrative permissions found',
    limited_rules: 'Only reviewed commands found in the reported rules.',
    unknown: 'Could not determine write permissions',
  };
  const protection = check.no_touch == null ? 'Unavailable' : check.no_touch ? 'On' : 'Off';
  const indexes = check.databases == null ? 'Not available for this account'
    : check.databases.map(({ index, keys }) => index + ' (' + keys.toLocaleString('en-US') + ')').join(', ') || 'None';
  return [['Indexes with keys', indexes], ['ACL check', acl[check.acl_assessment] ?? 'Unavailable'], ['Eviction metadata protection', protection]];
}

// One tooltip for every chart; text is set with textContent.
function showTip(evt, title, rows) {
  const tip = $('#tip'); tip.replaceChildren(el('div', 't', title));
  for (const [color, value, label, kind] of rows) {
    const r = el('div', 'r');
    if (color) { const k = el('i', kind === 'rect' ? 'sw' : 'lk'); k.style.background = color; r.append(k); }
    r.append(el('b', null, value), el('span', null, label)); tip.append(r);
  }
  tip.hidden = false;
  let px = evt.clientX, py = evt.clientY;
  if (!px && !py) { const b = evt.target.getBoundingClientRect(); px = b.left + b.width / 2; py = b.top; }
  let x = px + 12, y = py + 12; const w = tip.offsetWidth, h = tip.offsetHeight;
  if (x + w > innerWidth - 8) x = px - w - 12;
  if (y + h > innerHeight - 8) y = py - h - 12;
  tip.style.left = x + 'px'; tip.style.top = y + 'px';
}
const hideTip = () => ($('#tip').hidden = true);
function copyText(text) { (navigator.clipboard ? navigator.clipboard.writeText(text) : Promise.reject()).then(() => toast('Copied.'), () => { window.prompt('Copy this text:', text); }); }

// ---------- data ----------
let targets = [];
let info = null;
const transient = new Map(); // alias -> 'queued' | 'checking' while a test runs
function stateOf(t) {
  if (transient.has(t.alias)) return transient.get(t.alias);
  if (t.disabled) return 'disabled';
  if (t.problem) return 'failed';
  const c = t.last_check;
  if (!c) return 'untested';
  if (c.outcome !== 'ok') return 'failed';
  return checkState(t.engine, c);
}
async function loadTargets() {
  targets = await api('targets');
  targets.sort((a, b) => a.project.localeCompare(b.project) || a.alias.localeCompare(b.alias));
}
async function refreshTarget(alias) {
  const [fresh] = await api('targets?alias=' + encodeURIComponent(alias));
  const i = targets.findIndex((t) => t.alias === alias);
  if (fresh && i >= 0) targets[i] = fresh;
}

// ---------- Connections ----------
const ui = { q: '', env: '', engine: '', state: '', collapsed: new Set(), running: false };
function visible() {
  const q = ui.q.toLowerCase();
  return targets.filter((t) => {
    const st = stateOf(t);
    if (ui.state === 'disabled' ? !t.disabled : ui.state && t.disabled) return false;
    if (ui.state === 'ok' && !['ok', 'warn'].includes(st)) return false;
    if (['warn', 'failed', 'untested'].includes(ui.state) && st !== ui.state) return false;
    return (!q || t.alias.toLowerCase().includes(q) || (t.database ?? '').toLowerCase().includes(q)) && (!ui.env || t.environment === ui.env) && (!ui.engine || t.engine === ui.engine);
  });
}
function renderSummary() {
  const on = targets.filter((t) => !t.disabled);
  const n = (fn) => on.filter((t) => fn(stateOf(t))).length;
  const items = [
    ['ok', 'Connected', n((s) => ['ok', 'warn'].includes(s))],
    ['warn', 'Warnings', n((s) => s === 'warn')],
    ['failed', 'Failed', n((s) => s === 'failed')],
    ['untested', 'Not tested', n((s) => s === 'untested')],
    ['disabled', 'Disabled', targets.length - on.length],
  ];
  $('#summary').replaceChildren(...items.map(([key, label, count]) => {
    const b = el('button', 'sum'); b.setAttribute('aria-pressed', String(ui.state === key));
    const l = el('span', 'l'); l.append(statusIcon(key), document.createTextNode(label));
    b.append(el('span', 'n', count), l);
    b.onclick = () => { ui.state = ui.state === key ? '' : key; renderConnections(); };
    return b;
  }));
  const projects = new Set(targets.map((t) => t.project)).size;
  $('#connSub').textContent = targets.length ? `${targets.length} connections in ${projects} project${projects === 1 ? '' : 's'} · click a status to filter` : 'No connections yet';
}
function row(t) {
  const st = stateOf(t); const c = t.last_check;
  const r = el('div', 'row' + (t.disabled ? ' off' : ''));
  const s = el('div'); s.title = STATE_LABEL[st]; s.append(statusIcon(st), el('span', 'sr', STATE_LABEL[st]));
  const main = el('div'); main.style.minWidth = 0;
  const ab = el('button', 'aliasbtn'); ab.type = 'button'; ab.title = 'Show details'; ab.append(el('span', 'alias', t.alias)); ab.onclick = () => openDetails(t.alias);
  const line = el('div'); line.style.cssText = 'display:flex;align-items:center;min-width:0'; line.append(ab);
  if (t.disabled) line.append(el('span', 'pill', 'Disabled'));
  main.append(line);
  if (t.disabled) main.append(el('div', 'db', 'Disabled · hidden from agents' + (t.database == null ? '' : ' · ' + t.database)));
  else if (t.problem) main.append(el('div', 'issue', t.problem));
  else if (st === 'failed') { const i = el('div', 'issue'); i.title = c.error?.message ?? ''; i.append(el('code', null, c.outcome), document.createTextNode(c.error?.message ?? '')); main.append(i); }
  else if (st === 'warn') {
    const i = el('div', 'issue'); i.title = (c.warnings ?? []).join(' ');
    if (t.engine === 'redis') i.textContent = STATE_LABEL.warn;
    else i.append(el('code', null, 'PRIVILEGED'), document.createTextNode('Elevated account. Use a read-only user.'));
    main.append(i);
  }
  else main.append(el('div', 'db', t.database));
  const stat = el('div', 'stat');
  const busy = ['checking', 'queued'].includes(st);
  stat.append(el('div', 'num', c && !busy ? fmtMs(c.duration) : '—'), el('div', 'when', st === 'checking' ? 'checking…' : st === 'queued' ? 'queued' : c ? agoMs(c.started) : 'never'));
  const acts = el('div', 'acts');
  acts.append(toggle(t));
  const test = el('button', 'btn small', 'Test'); test.disabled = busy || t.disabled; test.title = t.disabled ? 'Enable the connection to test it' : ''; test.onclick = () => runTests([t]); acts.append(test);
  const more = el('button', 'btn small', 'Details'); more.onclick = () => openDetails(t.alias); acts.append(more);
  r.append(s, engineIcon(t.engine), main, el('span', 'env ' + t.environment, t.environment === 'production' ? 'prod' : t.environment), stat, acts);
  return r;
}
// Switch that enables or disables a connection for agents, used in each row and in the details popup.
function toggle(t) {
  const sw = el('button', 'switch'); sw.type = 'button'; sw.setAttribute('role', 'switch'); sw.setAttribute('aria-checked', String(!t.disabled));
  sw.setAttribute('aria-label', (t.disabled ? 'Enable ' : 'Disable ') + t.alias); sw.title = t.disabled ? 'Disabled: hidden from agents. Click to enable.' : 'Enabled for agents. Click to disable.';
  sw.disabled = transient.has(t.alias);
  sw.onclick = () => { sw.disabled = true; setDisabled(t, !t.disabled); };
  return sw;
}
function renderConnections() {
  renderSummary();
  const list = visible();
  const box = $('#groups'); box.replaceChildren();
  if (!targets.length) {
    const e = el('div', 'empty'); e.append(el('div', null, 'Add your first connection, or import a file from a teammate.'));
    const add = el('button', 'btn primary', 'Add connection'); add.onclick = () => addDialog.open(); e.append(add); box.append(e);
  } else if (!list.length) box.append(el('div', 'empty', 'No connections match these filters.'));
  for (const project of [...new Set(list.map((t) => t.project))]) {
    const items = list.filter((t) => t.project === project);
    const g = el('div', 'grp'); const open = !ui.collapsed.has(project);
    g.setAttribute('aria-expanded', String(open)); g.tabIndex = 0;
    const meta = el('span', 'meta');
    for (const key of ['ok', 'warn', 'failed', 'untested', 'disabled']) {
      const n = items.filter((t) => stateOf(t) === key).length;
      if (n) { const s = el('span'); s.style.cssText = 'display:inline-flex;gap:4px;align-items:center'; s.title = STATE_LABEL[key]; s.append(statusIcon(key), document.createTextNode(n)); meta.append(s); }
    }
    g.append(el('span', 'chev', '▾'), el('b', null, project), el('span', 'muted', items.length + (items.length === 1 ? ' connection' : ' connections')), el('span', 'spacer'), meta);
    g.onclick = g.onkeydown = (e) => { if (e.type === 'keydown' && e.key !== 'Enter') return; open ? ui.collapsed.add(project) : ui.collapsed.delete(project); renderConnections(); };
    box.append(g);
    if (open) for (const t of items) box.append(row(t));
  }
  const enabled = targets.filter((t) => !t.disabled); const testable = list.filter((t) => !t.disabled);
  const btn = $('#testAll'); btn.disabled = ui.running || !testable.length;
  btn.textContent = ui.running ? 'Testing…' : testable.length !== enabled.length ? `Test ${testable.length} shown` : `Test all ${enabled.length}`;
  if (details.alias && !$('#detailsOv').hidden) renderDetails();
}
// Runs doctor checks six at a time; each row updates as its check finishes.
async function runTests(list) {
  const pending = list.filter((t) => !t.disabled && !transient.has(t.alias));
  if (!pending.length) return;
  pending.forEach((t) => transient.set(t.alias, 'queued'));
  const many = pending.length > 1; if (many) ui.running = true;
  renderConnections();
  const queue = [...pending]; let done = 0; const started = performance.now(); const unreachable = [];
  const progress = () => {
    if (!many) return;
    const p = $('#progress'); p.replaceChildren();
    const m = el('div', 'meter'); const fill = el('i'); fill.style.width = (100 * done / pending.length) + '%'; m.append(fill);
    p.append(m, el('span', null, `Checking ${done} of ${pending.length} · 6 at a time`));
  };
  progress();
  async function worker() {
    while (queue.length) {
      const t = queue.shift(); transient.set(t.alias, 'checking'); renderConnections();
      try { await api('run', { args: ['doctor', t.alias] }); } catch (err) { unreachable.push(t.alias); if (!many) toast(t.alias + ': ' + err.message); }
      try { await refreshTarget(t.alias); } catch { /* keep the previous row */ }
      transient.delete(t.alias); done++; progress(); renderConnections();
    }
  }
  await Promise.all(Array.from({ length: Math.min(6, pending.length) }, worker));
  if (many) {
    ui.running = false; renderConnections();
    const checked = pending.filter((t) => !unreachable.includes(t.alias)).map((t) => targets.find((x) => x.alias === t.alias)).filter(Boolean);
    const failed = checked.filter((t) => stateOf(t) === 'failed');
    const connected = checked.filter((t) => ['ok', 'warn'].includes(stateOf(t)));
    const p = $('#progress'); p.replaceChildren();
    p.append(statusIcon(failed.length || unreachable.length ? 'failed' : 'ok'), el('span', null, `Checked ${pending.length} in ${((performance.now() - started) / 1000).toFixed(1)} s · ${connected.length} connected · ${failed.length} failed` + (unreachable.length ? ` · ${unreachable.length} could not be checked (db-work did not answer)` : '')));
    if (failed.length) { const b = el('button', 'btn small', `Retest failed (${failed.length})`); b.onclick = () => runTests(failed); p.append(b); }
  }
}
async function setDisabled(t, disabled) {
  try {
    await api('targets/disable', { alias: t.alias, disabled });
    await refreshTarget(t.alias); renderConnections();
    toast(t.alias + (disabled ? ' disabled. Agents can no longer use it.' : ' enabled. Agents can use it again.'));
  } catch (err) { toast(err.message); }
}
// Copies the full URI, password included. The service gives it out only on the computer running
// db-work; the page never shows it.
async function copyURI(t) {
  let uri;
  try { ({ uri } = await api('targets/uri', { alias: t.alias })); } catch (err) { toast(err.message); return; }
  try { await navigator.clipboard.writeText(uri); toast('URI copied. It contains the password, so paste it only somewhere private.'); }
  catch { window.prompt('Copy this URI. It contains the password:', uri); }
}
// Deletes a connection added in the dashboard, after the user confirms. Past activity stays.
async function deleteTarget(t) {
  const what = t.credential === 'saved' ? ' Its saved URI is removed from this computer.' : '';
  if (!confirm(`Delete ${t.alias}?${what} Agents can no longer use this alias. This cannot be undone.`)) return;
  try {
    await api('targets/delete', { alias: t.alias });
    closeOverlay(); await loadTargets(); renderConnections();
    toast(t.alias + ' deleted.');
  } catch (err) { toast(err.message); }
}
function initConnections() {
  $('#envSeg').replaceChildren(...[['', 'All'], ['production', 'Prod'], ['beta', 'Beta'], ['local', 'Local']].map(([v, label]) => {
    const b = el('button', null, label); b.setAttribute('aria-pressed', String(ui.env === v));
    b.onclick = () => { ui.env = v; for (const x of $('#envSeg').children) x.setAttribute('aria-pressed', String(x === b)); renderConnections(); };
    return b;
  }));
  $('#q').oninput = (e) => { ui.q = e.target.value; renderConnections(); };
  $('#engine').onchange = (e) => { ui.engine = e.target.value; renderConnections(); };
  $('#testAll').onclick = () => runTests(visible());
  $('#addBtn').onclick = () => addDialog.open();
  $('#importBtn').onclick = () => $('#importFile').click();
  $('#importFile').onchange = readImportFile;
  $('#exportBtn').onclick = exportFile;
  document.addEventListener('keydown', (e) => { if (e.key === '/' && !['INPUT', 'TEXTAREA', 'SELECT'].includes(document.activeElement.tagName) && document.querySelector('.overlay:not([hidden])') === null) { e.preventDefault(); $('#q').focus(); } });
}

// ---------- export ----------
async function exportFile() {
  try {
    const { file, missing } = await api('export', {});
    const link = document.createElement('a');
    link.href = URL.createObjectURL(new Blob([JSON.stringify(file, null, 2) + '\n'], { type: 'application/json' }));
    link.download = 'db-work-connections-' + file.exported_at.slice(0, 10) + '.json';
    link.click(); URL.revokeObjectURL(link.href);
    toast(`Exported ${file.targets.length} connection${file.targets.length === 1 ? '' : 's'}. The file contains passwords in plain text; share it only privately.` + (missing.length ? ' Without credentials: ' + missing.join(', ') + '.' : ''));
  } catch (err) { toast(err.message); }
}

// ---------- overlays ----------
function openOverlay(id) { document.querySelectorAll('.overlay').forEach((o) => (o.hidden = o.id !== id)); document.body.style.overflow = 'hidden'; }
function closeOverlay() { document.querySelectorAll('.overlay').forEach((o) => (o.hidden = true)); document.body.style.overflow = ''; details.alias = null; hideTip(); }
document.querySelectorAll('.overlay').forEach((o) => o.addEventListener('click', (e) => { if (e.target === o || e.target.closest('[data-close]')) closeOverlay(); }));
document.addEventListener('keydown', (e) => { if (e.key === 'Escape') closeOverlay(); });

// ---------- details panel ----------
const details = { alias: null, stats: null };
async function openDetails(alias) {
  details.alias = alias; details.stats = null; renderDetails(); openOverlay('detailsOv');
  try { details.stats = await api(`stats?range=14d&target=${encodeURIComponent(alias)}&tz=${new Date().getTimezoneOffset()}`); } catch { details.stats = false; }
  if (details.alias === alias) renderDetails();
}
function kvList(pairs) {
  const kv = el('dl', 'kv');
  for (const [k, v, mono] of pairs) if (v != null && v !== '') kv.append(el('dt', null, k), el('dd', mono ? 'mono' : null, v));
  return kv;
}
function renderDetails() {
  const t = targets.find((x) => x.alias === details.alias); const d = $('#drawer');
  if (!t) { d.replaceChildren(el('div', 'empty', 'This connection no longer exists.')); return; }
  const st = stateOf(t); const c = t.last_check; const busy = ['checking', 'queued'].includes(st);
  const head = el('div', 'dhd');
  const l1 = el('div', 'line1'); l1.append(engineIcon(t.engine, 18), el('span', 'alias', t.alias), el('span', 'spacer'));
  const x = el('button', 'icon-btn', '✕'); x.setAttribute('aria-label', 'Close'); x.onclick = closeOverlay; l1.append(x);
  const badges = el('div', 'badges'); badges.append(statusIcon(st), el('span', 'env ' + t.environment, t.environment === 'production' ? 'prod' : t.environment), document.createTextNode(STATE_LABEL[st] + (c && !busy && !t.disabled ? ' · checked ' + agoMs(c.started) : '')));
  const acts = el('div', 'actions2'); acts.style.alignItems = 'center';
  const test = el('button', 'btn small', st === 'checking' ? 'Testing…' : 'Test now'); test.disabled = t.disabled || busy; test.onclick = () => runTests([t]);
  const edit = el('button', 'btn small', 'Edit'); edit.onclick = () => addDialog.open(t);
  const sw = toggle(t); const swl = el('label', 'muted'); swl.style.cssText = 'display:inline-flex;gap:6px;align-items:center;font-size:13px;margin-left:6px'; swl.append(sw, document.createTextNode(t.disabled ? 'Disabled for agents' : 'Enabled for agents'));
  acts.append(test, edit, swl);
  if (t.source === 'dashboard') {
    const del = el('button', 'btn small danger', 'Delete'); del.disabled = busy; del.title = 'Delete this connection and its saved credentials';
    del.onclick = () => deleteTarget(t); acts.append(el('span', 'spacer'), del);
  }
  head.append(l1, badges, acts);
  const parts = [head];
  if (t.problem) parts.push(el('div', 'banner', t.problem));
  if (t.disabled) { const b = el('div', 'banner'); b.append(statusIcon('info'), el('span', null, 'Disabled. Agents get TARGET_DISABLED if they try this alias, and Test all skips it. The credentials stay saved, so enabling it again needs nothing else.')); parts.push(b); }
  const s1 = el('div', 'sec'); s1.append(el('h3', null, 'Last check'));
  if (busy) { const p = el('div', 'oc'); p.append(el('div', 'spin'), document.createTextNode(' Checking…')); s1.append(p); }
  else if (!c) s1.append(el('p', 'muted', 'Not tested yet. Use Test now.'));
  else if (c.outcome !== 'ok') s1.append(kvList([['Result', c.outcome, true], ['Meaning', c.error?.message], ['Took', fmtMs(c.duration)], ['When', new Date(c.started).toLocaleString()]]));
  else {
    const connected = t.engine === 'redis' && checkState(t.engine, c) === 'warn' ? STATE_LABEL.warn : 'Connected';
    s1.append(kvList([['Result', connected + ' in ' + fmtMs(c.duration)], ['Server', c.server, true], ['Signed in as', c.identity, true], ...checkFields(t.engine, c), ['When', new Date(c.started).toLocaleString()]]));
    for (const w of c.warnings ?? []) { const row = el('div', 'issue'); row.style.cssText = 'white-space:normal;display:flex;gap:6px;margin-top:6px'; row.append(statusIcon(/privileged|elevated/i.test(w) ? 'warn' : 'info'), el('span', null, w)); s1.append(row); }
  }
  parts.push(s1);
  const twins = targets.filter((o) => o !== t && t.database != null && o.database === t.database && o.engine === t.engine && o.host && o.host === t.host);
  const s2 = el('div', 'sec'); s2.append(el('h3', null, 'Connection'));
  s2.append(kvList([
    ['Engine', ENGINE[t.engine]?.name ?? t.engine], [databaseLabel(t.engine), t.database, true], ['Host', t.host ?? (t.credential_set ? null : 'Credential not set'), true],
    ['Credentials', t.credential === 'saved' ? 'URI saved on this computer' : `Environment variable ${t.env_key}` + (t.credential_set ? '' : ' (not set)')],
    ['Stored in', t.source === 'dashboard' ? 'Dashboard (personal.sqlite)' : 'config.json'],
    ['Added', t.created ? new Date(t.created).toLocaleDateString(undefined, { day: 'numeric', month: 'short', year: 'numeric' }) : null],
    ['Same database as', twins.map((o) => o.alias).join(', '), true],
  ]));
  const cp = el('button', 'btn small', 'Copy URI'); cp.onclick = () => copyURI(t);
  const cpRow = el('div'); cpRow.style.cssText = 'display:flex;gap:8px;align-items:center;margin-top:8px;flex-wrap:wrap'; cpRow.append(cp);
  if (info?.viewer === 'remote') { cp.disabled = true; cpRow.append(el('span', 'muted', 'Only on the computer running db-work, because the URI contains the password.')); }
  else if (!t.credential_set) { cp.disabled = true; cpRow.append(el('span', 'muted', 'The credential is not set.')); }
  s2.append(cpRow);
  parts.push(s2);
  const s3 = el('div', 'sec'); s3.append(el('h3', null, 'Last 14 days'));
  const s4 = el('div', 'sec'); s4.append(el('h3', null, 'Recent calls'));
  const chart = el('div');
  if (details.stats === null) s3.append(el('p', 'muted', 'Loading…'));
  else if (details.stats === false) s3.append(el('p', 'muted', 'Activity could not be loaded.'));
  else {
    const { totals, buckets, recent } = details.stats;
    const minis = el('div', 'minis');
    for (const [lab, val] of [['Calls', fmtN(totals.calls)], ['Failure rate', totals.calls ? (100 * totals.failed / totals.calls).toFixed(1) + '%' : '—'], ['Median latency', fmtMs(totals.p50)]]) { const m = el('div', 'mini'); m.append(el('div', 'lab', lab), el('div', 'val', val)); minis.append(m); }
    s3.append(minis, el('div', 'muted', 'Calls per day'), chart);
    if (!recent.length) s4.append(el('p', 'muted', 'No calls in the last 14 days.'));
    else {
      const tb = el('table'); const hr = el('tr'); for (const h of ['When', 'Command', 'Outcome', 'Duration']) hr.append(el('th', null, h)); tb.append(hr);
      for (const r of recent.slice(0, 6)) {
        const tr = el('tr'); const oc = el('td'); const o = el('span', 'oc'); o.append(statusIcon(r.outcome === 'ok' ? 'ok' : 'failed'), document.createTextNode(r.outcome)); oc.append(o);
        tr.append(el('td', 'muted', agoMs(r.started)), el('td', null, r.command), oc, el('td', 'num', fmtMs(r.duration))); tb.append(tr);
      }
      s4.append(tb);
    }
    const link = el('button', 'link', 'Show all calls for this connection in Activity'); link.style.marginTop = '8px';
    link.onclick = () => { closeOverlay(); act.target = t.alias; fillTargetFilter(); location.hash = '#activity'; };
    s4.append(link);
  }
  const grid1 = el('div', 'dgrid'); grid1.append(s1, s2);
  const grid2 = el('div', 'dgrid'); grid2.append(s3, s4);
  d.replaceChildren(...parts.filter((p) => p !== s1 && p !== s2), grid1, grid2);
  if (details.stats) miniColumns(chart, details.stats.buckets);
}
// Single-series column chart for the details panel, with a tooltip per day.
function miniColumns(box, pts) {
  const W = 430, H = 92, m = { l: 26, r: 4, t: 6, b: 18 };
  const svg = sv('svg', { width: '100%', height: H, viewBox: `0 0 ${W} ${H}`, role: 'img', 'aria-label': 'Calls per day for this connection' });
  const max = Math.max(4, ...pts.map((p) => p.calls)); const step = niceStep(max, 2); const top = Math.ceil(max / step) * step;
  axes(svg, W, H, m, top, step, fmtN);
  const band = (W - m.l - m.r) / pts.length; const bw = Math.min(14, band * 0.6); const y = (v) => m.t + (H - m.t - m.b) * (1 - v / top);
  pts.forEach((p, i) => {
    const x = m.l + band * i + (band - bw) / 2; const h = y(0) - y(p.calls); const rr = Math.min(3, bw / 2, h);
    if (p.calls) svg.append(sv('path', { d: `M${x},${y(0)}V${y(p.calls) + rr}Q${x},${y(p.calls)} ${x + rr},${y(p.calls)}H${x + bw - rr}Q${x + bw},${y(p.calls)} ${x + bw},${y(p.calls) + rr}V${y(0)}Z`, fill: 'var(--s1)' }));
    const hit = sv('rect', { x: m.l + band * i, y: m.t, width: band, height: H - m.t - m.b, fill: 'transparent', tabindex: 0 });
    const on = (e) => showTip(e, new Date(p.start).toLocaleDateString(undefined, { weekday: 'short', month: 'short', day: 'numeric' }), [[null, fmtN(p.calls), 'calls'], [null, fmtN(p.failed), 'failed']]);
    hit.addEventListener('pointermove', on); hit.addEventListener('focus', on); hit.addEventListener('pointerleave', hideTip); hit.addEventListener('blur', hideTip);
    svg.append(hit);
    if (i % 3 === 1) { const tx = sv('text', { x: m.l + band * (i + 0.5), y: H - 4, 'text-anchor': 'middle' }); tx.textContent = new Date(p.start).toLocaleDateString(undefined, { month: 'short', day: 'numeric' }); svg.append(tx); }
  });
  box.replaceChildren(svg);
}

// ---------- import preview ----------
const imp = { file: null, name: '', entries: [], showSame: false };
async function readImportFile() {
  const input = $('#importFile'); const chosen = input.files[0]; input.value = '';
  if (!chosen) return;
  try {
    let data; try { data = JSON.parse(await chosen.text()); } catch { throw Error('The selected file is not valid JSON.'); }
    const entries = await api('import/preview', { file: data });
    Object.assign(imp, { file: data, name: chosen.name, showSame: false, entries: entries.map((x) => ({ ...x, checked: ['new', 'nocred'].includes(x.kind) })) });
    renderImport(); openOverlay('importOv');
  } catch (err) { toast(err.message); }
}
const KIND = { new: ['ok', 'New'], nocred: ['warn', 'New, no credential'], differs: ['info', 'Replaces yours'], same: ['untested', 'Identical'], invalid: ['failed', 'Cannot import'] };
function renderImport() {
  const when = imp.file.exported_at ? new Date(imp.file.exported_at).toLocaleDateString(undefined, { day: 'numeric', month: 'short', year: 'numeric' }) : 'an unknown date';
  $('#impFile').textContent = `${imp.name} · exported ${when} · ${imp.entries.length} connection${imp.entries.length === 1 ? '' : 's'}`;
  const c = $('#impCounts'); c.replaceChildren();
  const n = (k) => imp.entries.filter((x) => x.kind === k).length;
  for (const [k, label] of [['new', 'new'], ['nocred', 'need a credential'], ['differs', 'differ from yours'], ['same', 'identical'], ['invalid', 'invalid']]) if (n(k)) { const ch = el('span', 'chip'); ch.append(el('b', null, String(n(k))), document.createTextNode(' ' + label)); c.append(ch); }
  const t = $('#impTable'); t.replaceChildren();
  const hr = el('tr'); for (const h of ['', 'Connection', 'Env', 'Status']) hr.append(el('th', null, h)); t.append(hr);
  for (const x of imp.entries) {
    if (x.kind === 'same' && !imp.showSame) continue;
    const tr = el('tr', ['same', 'invalid'].includes(x.kind) ? 'same' : null);
    const cb = el('td', 'c');
    if (!['same', 'invalid'].includes(x.kind)) { const i = el('input'); i.type = 'checkbox'; i.checked = x.checked; i.setAttribute('aria-label', 'Import ' + x.alias); i.onchange = () => { x.checked = i.checked; renderImport(); }; cb.append(i); }
    const main = el('td'); main.append(el('div', 'alias', x.alias || '(no alias)'), el('div', 'db', (x.engine ?? '?') + ' · ' + (x.database ?? '?') + (x.disabled ? ' · disabled in the file' : '')));
    const env = el('td'); if (x.environment) env.append(el('span', 'env ' + x.environment, x.environment === 'production' ? 'prod' : x.environment));
    const st = el('td'); const s = el('span', 'st'); s.append(statusIcon(KIND[x.kind][0]), document.createTextNode(KIND[x.kind][1])); st.append(s);
    if (x.kind === 'differs') st.append(el('div', 'what', x.changes.join('. ') + '. Tick to replace your version.'));
    if (x.kind === 'nocred') st.append(el('div', 'what', `Add ${x.needs} to your .env after importing.`));
    if (x.kind === 'same') st.append(el('div', 'what', 'Already set up. Skipped.'));
    if (x.kind === 'invalid') st.append(el('div', 'what', x.changes.join(' ')));
    tr.append(cb, main, env, st); t.append(tr);
  }
  const sameCount = n('same');
  if (sameCount) {
    const tr = el('tr', 'same'); const td = el('td'); td.colSpan = 4;
    const b = el('button', 'link', imp.showSame ? 'Hide identical connections' : `${sameCount} identical connection${sameCount === 1 ? ' is' : 's are'} already set up and will be skipped. Show them`);
    b.style.marginLeft = '26px'; b.onclick = () => { imp.showSame = !imp.showSame; renderImport(); };
    td.append(b); tr.append(td); t.append(tr);
  }
  const count = imp.entries.filter((x) => x.checked).length;
  const go = $('#impGo'); go.textContent = count ? `Import ${count} connection${count === 1 ? '' : 's'}` : 'Nothing selected'; go.disabled = !count;
}
$('#impGo').onclick = async () => {
  const aliases = imp.entries.filter((x) => x.checked).map((x) => x.alias);
  const go = $('#impGo'); go.disabled = true;
  try {
    const { results } = await api('import', { file: imp.file, aliases, replace: true });
    closeOverlay(); await loadTargets(); renderConnections();
    const ok = results.filter((r) => ['imported', 'replaced'].includes(r.result)); const failed = results.filter((r) => r.result === 'failed');
    toast(`Imported ${ok.length} connection${ok.length === 1 ? '' : 's'}.` + (failed.length ? ' Failed: ' + failed.map((r) => r.alias + ' (' + r.message + ')').join('; ') : ''));
    if ($('#impTest').checked) runTests(ok.map((r) => targets.find((t) => t.alias === r.alias)).filter((t) => t && !t.disabled));
  } catch (err) { toast(err.message); go.disabled = false; }
};

// ---------- add / edit dialog ----------
const addDialog = (() => {
  const ENVS = [['production', 'Production', 'Live data. Use a read-only user.'], ['beta', 'Beta', 'Shared test environment.'], ['local', 'Local', 'This computer or a dev container.']];
  const f = { env: '', engine: 'mongo', cred: 'uri', inferEngine: true, aliasEdited: false, tested: null, editing: null };
  function renderEnvs() {
    $('#envs').replaceChildren(...ENVS.map(([v, name, desc]) => {
      const b = el('button', 'envc'); b.type = 'button'; b.setAttribute('role', 'radio'); b.setAttribute('aria-checked', String(f.env === v));
      const t = el('span', 'top2'); t.append(el('span', 'radio'), document.createTextNode(name));
      if (v === 'production') { const p = el('span', 'env production', 'prod'); p.style.marginLeft = 'auto'; t.append(p); }
      b.append(t, el('small', null, desc)); b.onclick = () => { f.env = v; f.tested = null; changed(); };
      return b;
    }));
    const note = $('#prodNote'); note.hidden = f.env !== 'production';
    note.replaceChildren(statusIcon('info'), el('span', null, 'Production connections get a PROD badge everywhere, and agents see the environment in every result. db-work only reads, but the account you enter should be read-only too.'));
  }
  function validRedisIndex(text) {
    return /^(0|[1-9][0-9]{0,9})$/.test(text) && !/[^0-9]/.test(text) && Number(text) <= 2147483647;
  }
  function validRedisAuthority(authority) {
    const m = /^(\[[0-9a-f:.]+\]|[^:[\]]+)(?::([0-9]+))?$/i.exec(authority);
    if (!m || (m[2] && (Number(m[2]) < 1 || Number(m[2]) > 65535))) return false;
    const host = m[1];
    if (host.startsWith('[')) {
      try { return Boolean(new URL('http://' + host).hostname); } catch { return false; }
    }
    const name = host.replace(/\.$/, '');
    if (name.includes('.') && /^[0-9.]+$/.test(name)) {
      const octets = host.split('.');
      return octets.length === 4 && octets.every((octet) => validRedisIndex(octet) && Number(octet) <= 255);
    }
    return name.length <= 253 && name.split('.').every((label) => /^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/i.test(label));
  }
  function parseRedisURI(text) {
    const invalid = { error: 'Enter a valid Redis connection URI.' };
    if (text.length > 16384 || /[^\x21-\x7e]|[?#\\;]/.test(text)) return invalid;
    const m = /^(rediss?):\/\/([^/]+)(?:\/([0-9]*))?$/.exec(text);
    if (!m || (m[3] && !validRedisIndex(m[3]))) return invalid;
    const authority = m[2].split('@');
    const host = authority.at(-1);
    if (authority.length > 2 || !validRedisAuthority(host)) return invalid;
    let user = '';
    let hasPassword = false;
    if (authority.length === 2) {
      const credentials = authority[0].split(':');
      const [username, password] = credentials;
      const valid = (value, max) => /^(?:[a-z0-9._~+-]|%[a-f0-9]{2})*$/i.test(value) && value.replace(/%[a-f0-9]{2}/gi, 'x').length <= max;
      hasPassword = password !== undefined;
      if (credentials.length > 2 || !valid(username, 512) || (hasPassword ? !password || !valid(password, 8192) : !username)) return invalid;
      try { user = decodeURIComponent(username); } catch { user = 'Unavailable'; }
      if (user && !/^[a-z0-9_.@-]{1,128}$/i.test(user)) user = 'Unavailable';
    }
    return { engine: 'redis', host, user, hasPassword, database: m[3] ?? '', tls: m[1] === 'rediss' };
  }
  function parseUri(text) {
    if (/^rediss?:/i.test(text.trim())) return parseRedisURI(text);
    const m = /^([a-z+]+):\/\/(?:([^:@/]*)(:[^@/]*)?@)?([^/?#]+)(?:\/([^?#]*))?(\?[^#]*)?/i.exec(text.trim());
    if (!text.trim()) return null;
    if (!m) return { error: 'This does not look like a connection URI.' };
    const engine = /^mongodb(\+srv)?$/i.test(m[1]) ? 'mongo' : /^postgres(ql)?$/i.test(m[1]) ? 'postgres' : null;
    if (!engine) return { error: 'Use a MongoDB, PostgreSQL or Redis connection URI.' };
    const q = new URLSearchParams(m[6] ?? '');
    const tls = /\+srv/i.test(m[1]) || q.get('tls') === 'true' || q.get('ssl') === 'true' || ['require', 'verify-ca', 'verify-full'].includes(q.get('sslmode'));
    let user = m[2] ?? ''; try { user = decodeURIComponent(user); } catch { /* keep raw */ }
    let database = m[5] ?? ''; try { database = decodeURIComponent(database); } catch { /* keep raw */ }
    return { engine, host: m[4], user, hasPassword: Boolean(m[3] && m[3].length > 1), database, tls };
  }
  function slug(db, project) { return db.toLowerCase().replace(new RegExp('^' + project.toLowerCase().replace(/[^a-z0-9]/g, '') + '_'), '').replace(/_(production|beta|local)$/, ''); }
  const placeholders = { mongo: 'mongodb://user:password@host:27017/database', postgres: 'postgres://user:password@host:5432/database', redis: 'rediss://user:password@host:6379/0' };
  const databaseInput = $('#database');
  const databaseValue = () => databaseInput.value.trim();
  function selectEngine(engine) {
    if (!f.editing && f.engine !== engine && (f.engine === 'redis' || engine === 'redis') && !databaseInput.dataset.edited) {
      databaseInput.value = '';
    }
    f.engine = engine;
  }
  function changed() {
    renderEnvs();
    const uri = $('#uri').value;
    const p = parseUri(uri);
    const redisInvolved = f.engine === 'redis' || p?.engine === 'redis';
    const useURI = f.cred === 'uri' || !redisInvolved;
    const inferred = useURI && f.inferEngine && p?.engine && p.engine !== f.engine;
    if (inferred) selectEngine(p.engine);
    for (const b of $('#engineSeg').children) b.setAttribute('aria-pressed', String(b.dataset.v === f.engine));
    for (const b of $('#credTabs').children) b.setAttribute('aria-selected', String(b.dataset.v === f.cred));
    $('#uriPane').hidden = f.cred !== 'uri'; $('#envPane').hidden = f.cred !== 'env';
    $('#uri').placeholder = f.editing ? 'Leave empty to keep the current credentials' : placeholders[f.engine];
    $('#parsed').replaceChildren(); $('#envParsed').replaceChildren();
    const parsed = f.cred === 'env' ? $('#envParsed') : $('#parsed'); const hint = $('#uriHint'); hint.className = 'hint'; hint.textContent = '';
    let uriError = p?.error;
    if (p?.engine && p.engine !== f.engine) uriError = 'URI must match the selected engine.';
    if (f.engine === 'redis' && uri && !p) uriError = 'Enter a valid Redis connection URI.';
    if (useURI && uriError) { hint.className = 'hint bad'; hint.textContent = uriError; }
    const chip = (k, v) => { const c = el('span', 'chip'); c.append(document.createTextNode(k + ' '), el('b', null, v)); parsed.append(c); };
    if (useURI && p && !uriError) {
      if (inferred) hint.textContent = 'Engine set to ' + ENGINE[p.engine].name + ' from the URI.';
      chip('Host', p.host || '—'); chip('User', p.engine === 'redis' && p.user && !p.hasPassword ? p.user + ' (not used without a password)' : p.user || 'none'); chip('Password', p.hasPassword ? 'set' : p.engine === 'redis' ? 'unset' : 'none'); chip('TLS', p.tls ? 'on' : 'off');
      if (p.engine !== 'redis' && p.database) chip('Database in URI', p.database);
    }
    const redis = f.engine === 'redis';
    $('#databaseField').hidden = redis;
    $('#envParsed').hidden = !redis;
    const keptCredentials = f.editing?.engine === 'redis' && (f.cred === 'uri'
      ? !uri && f.editing.credential === 'saved'
      : f.editing.credential === 'env' && f.editing.env_key === $('#envName').value.trim());
    if (redis && (!useURI || !uriError)) {
      const index = f.tested === 'ok' ? f.testedDatabase
        : (useURI && p?.database) || (keptCredentials && f.editing.database)
          || (f.editing?.engine === 'redis' && f.editing.configured_database) || '0';
      if (index) chip('Database index', index);
    }
    if (!redis && !f.editing && !databaseInput.dataset.edited && useURI && !uriError && p?.database) databaseInput.value = p.database;
    const db = redis ? '' : databaseValue();
    const dbOk = redis || Boolean(db);
    $('#dbHint').textContent = p?.database && db && p.database !== db ? 'db-work uses this name, not the one in the URI.' : 'Exact name. Each connection reads one database.';
    const project = projectValue();
    const locked = f.editing && f.editing.source !== 'dashboard';
    const projectValid = !project.includes(':');
    if (!f.aliasEdited && !locked && projectValid) {
      $('#alias').value = f.editing
        ? (project === f.editing.project ? f.editing.alias : withProject(f.editing.alias, project))
        : [project, f.env || 'env', db ? slug(db, project) : 'name'].join(':');
    }
    const alias = aliasValue();
    const colon = alias.indexOf(':');
    const group = colon < 0 ? 'other' : alias.slice(0, colon);
    const rename = f.editing && alias !== f.editing.alias;
    const name = rename ? `${f.editing.alias} → ${alias || '(enter alias)'}` : alias || '(enter alias)';
    $('#aliasPreview').textContent = `Saved as ${name}, in project ${group || '(empty)'}, environment ${f.env || '(select environment)'}.`;
    const taken = targets.some((t) => t.alias === alias && t.alias !== f.editing?.alias);
    const aliasHint = $('#aliasHint');
    aliasHint.className = taken ? 'hint bad' : 'hint';
    aliasHint.textContent = locked ? 'Rename this connection in config.json.'
      : taken ? 'Already used. Choose another alias, or edit the existing connection.'
        : !f.editing && !f.aliasEdited ? 'Suggested as project:environment:name. You can change it.' : '';
    const mismatch = !locked && alias && group !== project;
    $('#projectWarning').hidden = projectValid && !mismatch;
    $('#projectWarningText').textContent = !projectValid ? 'Project names cannot contain a colon.'
      : `This alias puts the connection in project ${group || '(empty)'} instead of ${project}.`;
    $('#fixProject').hidden = !projectValid;
    const credOk = f.cred === 'env' ? Boolean($('#envName').value.trim()) : !uriError && (f.editing || p);
    const ready = Boolean(f.env && dbOk && alias && !taken && credOk && (locked || projectValid));
    $('#test').disabled = !ready;
    const needsTest = !f.editing && f.cred === 'uri' && f.tested !== 'ok';
    $('#save').disabled = $('#saveAnother').disabled = !ready || needsTest;
    $('#saveAnother').hidden = Boolean(f.editing);
    $('#save').title = needsTest ? 'Test the connection first. A URI is saved only after a successful test.' : '';
  }
  function projectValue() {
    const value = $('#project').value;
    return value === f.editing?.project ? value : value.trim() || 'project';
  }
  function aliasValue() {
    const value = $('#alias').value;
    return value === f.editing?.alias ? value : value.trim();
  }
  function withProject(alias, project) {
    const colon = alias.indexOf(':');
    return project + (colon < 0 ? ':' + alias : alias.slice(colon));
  }
  function payload(forSave = false) {
    const body = { alias: aliasValue(), engine: f.engine, environment: f.env };
    const keepDatabase = f.editing?.engine === f.engine && !databaseInput.dataset.edited;
    if (f.engine !== 'redis' && !(forSave && keepDatabase)) body.database = keepDatabase ? f.editing.database : databaseValue();
    const uri = f.engine === 'redis' ? $('#uri').value : $('#uri').value.trim();
    if (f.cred === 'uri' && uri) body.uri = uri;
    if (f.cred === 'env' && $('#envName').value.trim() && !(f.editing && f.editing.env_key === $('#envName').value.trim() && f.editing.credential === 'env')) body.uri_env = $('#envName').value.trim();
    return body;
  }
  async function test() {
    const r = $('#result'); r.hidden = false; $('#formError').textContent = '';
    const head = el('div', 'rt'); head.append(el('div', 'spin'), document.createTextNode('Testing…')); r.replaceChildren(head);
    $('#test').disabled = true;
    let result;
    try { result = await api('targets/test', { ...payload(), alias: f.editing?.alias ?? aliasValue() }); } catch (err) { result = { ok: false, error: { code: err.code || 'ERROR', message: err.message } }; }
    r.replaceChildren();
    if (!result.ok) {
      f.tested = 'failed';
      const h = el('div', 'rt'); h.append(statusIcon('failed'), document.createTextNode(result.error.code)); r.append(h, el('div', 'w', result.error.message + ' Nothing was saved.'));
    } else {
      f.tested = 'ok'; const c = result.check;
      const engine = result.target.engine;
      f.testedDatabase = result.target.database;
      const state = checkState(engine, c);
      const connected = engine === 'redis' ? STATE_LABEL[state] : 'Connected';
      const h = el('div', 'rt'); h.append(statusIcon(state), document.createTextNode(connected + ' in ' + fmtMs(result.meta.duration_ms))); r.append(h);
      const dl = el('dl'); const add = (k, v) => { if (v != null && v !== '') dl.append(el('dt', null, k), el('dd', null, v)); };
      add('Server', c.server); add('Signed in as', c.identity);
      for (const [key, value] of checkFields(engine, c)) add(key, value);
      r.append(dl);
      for (const w of c.warnings ?? []) { const row = el('div', 'w'); row.append(statusIcon(/privileged|elevated/i.test(w) ? 'warn' : 'info'), el('span', null, w)); r.append(row); }
    }
    changed();
  }
  async function save(another) {
    $('#formError').textContent = '';
    const body = { ...payload(true), edit: Boolean(f.editing) };
    if (f.editing && body.alias !== f.editing.alias) {
      body.rename_from = f.editing.alias;
      if (!confirm(`Rename ${body.rename_from} to ${body.alias}? Update agents and notes that refer to the old name. Past activity keeps the old name.`)) return;
    }
    $('#save').disabled = $('#saveAnother').disabled = true;
    try {
      await api('targets', body);
      await loadTargets(); renderConnections();
      toast((f.editing ? 'Updated ' : 'Saved ') + body.alias + '.');
      if (another) { f.env = ''; f.tested = null; $('#result').hidden = true; $('#database').value = ''; delete $('#database').dataset.edited; f.aliasEdited = false; changed(); }
      else closeOverlay();
    } catch (err) { $('#formError').textContent = err.message; changed(); }
  }
  $('#engineSeg').onclick = (e) => {
    const engine = e.target.dataset.v;
    if (!engine) return;
    f.inferEngine = f.engine !== 'redis' && engine !== 'redis' && parseUri($('#uri').value)?.engine !== 'redis';
    selectEngine(engine); f.tested = null; changed();
  };
  $('#credTabs').onclick = (e) => { if (e.target.dataset.v) { f.cred = e.target.dataset.v; f.tested = null; changed(); } };
  $('#uri').oninput = () => { f.inferEngine = true; f.tested = null; $('#result').hidden = true; changed(); };
  $('#database').oninput = (e) => { e.target.dataset.edited = '1'; f.tested = null; changed(); };
  $('#project').oninput = changed;
  $('#fixProject').onclick = () => {
    $('#alias').value = withProject(aliasValue(), projectValue());
    f.aliasEdited = true;
    changed();
  };
  $('#envName').oninput = () => { f.tested = null; changed(); };
  $('#alias').oninput = () => { f.aliasEdited = true; changed(); };
  $('#eye').onclick = () => { const u = $('#uri'); const show = u.type === 'password'; u.type = show ? 'text' : 'password'; $('#eye').textContent = show ? 'Hide' : 'Show'; };
  $('#test').onclick = test;
  $('#save').onclick = () => save(false);
  $('#saveAnother').onclick = () => save(true);
  $('#form').onsubmit = (e) => e.preventDefault();
  // Opens the dialog empty for a new connection, or filled in for editing an existing one.
  function open(t) {
    f.editing = t ?? null; f.tested = null; f.aliasEdited = false; f.inferEngine = true;
    f.env = t ? t.environment : ''; f.engine = t ? t.engine : 'mongo'; f.cred = t && t.credential === 'env' ? 'env' : 'uri';
    $('#formTitle').textContent = t ? 'Edit connection' : 'Add connection';
    $('#uri').value = ''; $('#uri').type = 'password'; $('#eye').textContent = 'Show';
    $('#envName').value = t && t.credential === 'env' ? t.env_key ?? '' : '';
    databaseInput.value = t ? t.database : ''; delete databaseInput.dataset.edited;
    const locked = Boolean(t && t.source !== 'dashboard');
    $('#project').value = t ? t.project : ''; $('#project').disabled = locked;
    $('#alias').value = t ? t.alias : ''; $('#alias').readOnly = locked;
    $('#result').hidden = true; $('#formError').textContent = '';
    const list = $('#projects'); list.replaceChildren(...[...new Set(targets.map((x) => x.project))].map((p) => el('option', null, p)));
    changed(); openOverlay('addOv');
    setTimeout(() => (t ? $('#uri') : $('#envs button'))?.focus(), 0);
  }
  return { open };
})();

// ---------- Activity ----------
const act = { range: '7d', target: '', command: '' };
function niceStep(max, n = 4) { const raw = Math.max(max, 1) / n; const p = 10 ** Math.floor(Math.log10(raw)); const m = raw / p; return (m <= 1 ? 1 : m <= 2 ? 2 : m <= 2.5 ? 2.5 : m <= 5 ? 5 : 10) * p; }
function axes(svg, W, H, m, top, step, fmt) {
  for (let v = 0; v <= top + 1e-9; v += step) {
    const y = m.t + (H - m.t - m.b) * (1 - v / top);
    svg.append(sv('line', { x1: m.l, x2: W - m.r, y1: y, y2: y, stroke: v === 0 ? 'var(--axis)' : 'var(--grid)', 'stroke-width': 1 }));
    const t = sv('text', { x: m.l - 6, y: y + 3.5, 'text-anchor': 'end' }); t.textContent = fmt(v); svg.append(t);
  }
}
function bucketLabel(ms, long) {
  const d = new Date(ms);
  return act.range === '24h' ? d.toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit' }) : d.toLocaleDateString(undefined, long ? { weekday: 'short', month: 'short', day: 'numeric' } : { month: 'short', day: 'numeric' });
}
function xLabels(svg, pts, xAt, H) {
  const every = Math.ceil(pts.length / 6);
  pts.forEach((p, i) => { if ((pts.length - 1 - i) % every) return; const t = sv('text', { x: xAt(i), y: H - 6, 'text-anchor': 'middle' }); t.textContent = bucketLabel(p.start); svg.append(t); });
}
function noData(box) { box.replaceChildren(el('div', 'nodata', 'No calls in this period.')); }
// Stacked columns: succeeded at the baseline, failed on top, 2px surface gap.
function callsChart(pts) {
  const box = $('#callsChart'); if (!pts.some((p) => p.calls)) return noData(box);
  const W = box.clientWidth || 320, H = 200, m = { l: 38, r: 6, t: 8, b: 22 };
  const svg = sv('svg', { width: W, height: H, role: 'img', 'aria-label': 'Calls per period, succeeded and failed' });
  const max = Math.max(...pts.map((p) => p.calls)); const step = niceStep(max); const top = Math.ceil(max / step) * step;
  axes(svg, W, H, m, top, step, fmtN);
  const band = (W - m.l - m.r) / pts.length; const bw = Math.min(24, band * 0.62); const xAt = (i) => m.l + band * (i + 0.5);
  const y = (v) => m.t + (H - m.t - m.b) * (1 - v / top); const base = y(0);
  const wash = sv('rect', { y: m.t, height: H - m.t - m.b, width: band, fill: 'var(--wash)', opacity: 0 }); svg.append(wash);
  const topPath = (x0, y0, w, h) => { const r = Math.min(4, w / 2, h); return h <= 0 ? '' : `M${x0},${y0 + h}V${y0 + r}Q${x0},${y0} ${x0 + r},${y0}H${x0 + w - r}Q${x0 + w},${y0} ${x0 + w},${y0 + r}V${y0 + h}Z`; };
  pts.forEach((p, i) => {
    const ok = p.calls - p.failed; const x = xAt(i) - bw / 2; const yOk = y(ok);
    if (p.failed > 0) {
      if (ok > 0) svg.append(sv('rect', { x, y: yOk, width: bw, height: Math.max(0, base - yOk), fill: 'var(--s1)' }));
      const gap = ok > 0 ? 2 : 0; const yF = y(p.calls); const h = Math.max(1.5, yOk - gap - yF);
      svg.append(sv('path', { d: topPath(x, yOk - gap - h, bw, h), fill: 'var(--critical)' }));
    } else if (p.calls) svg.append(sv('path', { d: topPath(x, yOk, bw, base - yOk), fill: 'var(--s1)' }));
    const hit = sv('rect', { x: m.l + band * i, y: m.t, width: band, height: H - m.t - m.b, fill: 'transparent', tabindex: 0 });
    const on = (e) => { wash.setAttribute('x', m.l + band * i); wash.setAttribute('opacity', 1); showTip(e, bucketLabel(p.start, true), [[null, fmtN(p.calls), 'calls'], ['var(--s1)', fmtN(ok), 'succeeded', 'rect'], ['var(--critical)', fmtN(p.failed), 'failed', 'rect']]); };
    const off = () => { wash.setAttribute('opacity', 0); hideTip(); };
    hit.addEventListener('pointermove', on); hit.addEventListener('focus', on); hit.addEventListener('pointerleave', off); hit.addEventListener('blur', off);
    svg.append(hit);
  });
  xLabels(svg, pts, xAt, H); box.replaceChildren(svg);
}
// Median and 95th percentile on one millisecond axis, with a crosshair readout; empty periods leave gaps.
function latChart(pts) {
  const box = $('#latChart'); if (!pts.some((p) => p.calls)) return noData(box);
  const W = box.clientWidth || 320, H = 200, m = { l: 46, r: 58, t: 10, b: 22 };
  const svg = sv('svg', { width: W, height: H, role: 'img', 'aria-label': 'Median and 95th percentile latency' });
  const max = Math.max(...pts.map((p) => p.p95 ?? 0)); const step = niceStep(max); const top = Math.ceil(max / step) * step || 1;
  axes(svg, W, H, m, top, step, fmtMs);
  const xAt = (i) => m.l + (W - m.l - m.r) * (pts.length === 1 ? 0.5 : i / (pts.length - 1));
  const y = (v) => m.t + (H - m.t - m.b) * (1 - v / top);
  const series = [['p50', 'var(--s1)'], ['p95', 'var(--s2)']];
  for (const [k, c] of series) {
    let d = ''; let pen = false; const solo = [];
    pts.forEach((p, i) => { if (p[k] == null) { pen = false; return; } d += (pen ? 'L' : 'M') + xAt(i).toFixed(1) + ',' + y(p[k]).toFixed(1); if (!pen && (i === pts.length - 1 || pts[i + 1][k] == null)) solo.push(i); pen = true; });
    svg.append(sv('path', { d, fill: 'none', stroke: c, 'stroke-width': 2, 'stroke-linejoin': 'round', 'stroke-linecap': 'round' }));
    for (const i of solo) svg.append(sv('circle', { cx: xAt(i), cy: y(pts[i][k]), r: 3, fill: c }));
  }
  const lastI = pts.map((p) => p.p50 != null).lastIndexOf(true);
  if (lastI >= 0) {
    const last = pts[lastI]; const lx = xAt(lastI);
    const ly = series.map(([k]) => y(last[k])); if (Math.abs(ly[0] - ly[1]) < 13) ly[1] = ly[0] - 13;
    series.forEach(([k, c], j) => {
      svg.append(sv('circle', { cx: lx, cy: y(last[k]), r: 4, fill: c, stroke: 'var(--surface)', 'stroke-width': 2 }));
      const t = sv('text', { x: lx + 8, y: ly[j] + 3.5 }); t.textContent = fmtMs(last[k]); t.style.fill = 'var(--ink-2)'; svg.append(t);
    });
  }
  const cross = sv('line', { y1: m.t, y2: H - m.b, stroke: 'var(--axis)', 'stroke-width': 1, opacity: 0 }); svg.append(cross);
  const dots = series.map(([, c]) => { const d = sv('circle', { r: 4, fill: c, stroke: 'var(--surface)', 'stroke-width': 2, opacity: 0 }); svg.append(d); return d; });
  const hit = sv('rect', { x: m.l, y: m.t, width: W - m.l - m.r, height: H - m.t - m.b, fill: 'transparent' });
  hit.addEventListener('pointermove', (e) => {
    const bx = svg.getBoundingClientRect(); const i = Math.max(0, Math.min(pts.length - 1, Math.round((e.clientX - bx.left - m.l) / ((W - m.l - m.r) / Math.max(1, pts.length - 1)))));
    const p = pts[i]; cross.setAttribute('x1', xAt(i)); cross.setAttribute('x2', xAt(i)); cross.setAttribute('opacity', 1);
    series.forEach(([k], j) => { if (p[k] == null) { dots[j].setAttribute('opacity', 0); return; } dots[j].setAttribute('cx', xAt(i)); dots[j].setAttribute('cy', y(p[k])); dots[j].setAttribute('opacity', 1); });
    showTip(e, bucketLabel(p.start, true), p.calls ? [['var(--s2)', fmtMs(p.p95), '95th percentile'], ['var(--s1)', fmtMs(p.p50), 'median']] : [[null, 'No calls', '']]);
  });
  hit.addEventListener('pointerleave', () => { cross.setAttribute('opacity', 0); dots.forEach((d) => d.setAttribute('opacity', 0)); hideTip(); });
  svg.append(hit); xLabels(svg, pts, xAt, H); box.replaceChildren(svg);
}
function sparkline(values) {
  const v = values.map((x) => x ?? 0); const W = 104, H = 22;
  const s = sv('svg', { width: W, height: H, 'aria-hidden': 'true' });
  if (v.length < 2) return s;
  const max = Math.max(...v), min = Math.min(...v);
  const x = (i) => 2 + (W - 8) * i / (v.length - 1); const y = (n) => 3 + (H - 6) * (1 - (n - min) / (max - min || 1));
  s.append(sv('path', { d: v.map((n, i) => (i ? 'L' : 'M') + x(i) + ',' + y(n)).join(''), fill: 'none', stroke: 'var(--axis)', 'stroke-width': 1.5 }));
  s.append(sv('circle', { cx: x(v.length - 1), cy: y(v[v.length - 1]), r: 3, fill: 'var(--s1)' }));
  return s;
}
function dataTable(sel, heads, rows) {
  const t = el('table'); const hr = el('tr'); heads.forEach((h) => hr.append(el('th', null, h))); t.append(hr);
  rows.forEach((r) => { const tr = el('tr'); r.forEach((v, i) => tr.append(el('td', i ? 'num' : null, typeof v === 'number' ? fmtN(v) : v))); t.append(tr); });
  $(sel).replaceChildren(t);
}
async function renderActivity() {
  let s;
  try { s = await api(`stats?range=${act.range}&target=${encodeURIComponent(act.target)}&command=${encodeURIComponent(act.command)}&tz=${new Date().getTimezoneOffset()}`); }
  catch (err) { $('#tiles').replaceChildren(el('div', 'empty', err.message)); return; }
  const { totals: cur, previous: prev, buckets: pts } = s;
  const rate = (t) => (t.calls ? t.failed / t.calls : null);
  const rel = (a, b) => (a == null || !b ? null : a / b - 1);
  const tiles = [
    ['Calls', fmtN(cur.calls), rel(cur.calls, prev.calls), 'neutral', pts.map((p) => p.calls)],
    ['Failure rate', cur.calls ? (100 * rate(cur)).toFixed(1) + '%' : '—', rate(cur) != null && rate(prev) != null ? rate(cur) - rate(prev) : null, 'downGood', pts.map((p) => (p.calls ? p.failed / p.calls : 0)), true],
    ['Median latency', fmtMs(cur.p50), rel(cur.p50, prev.p50), 'downGood', pts.map((p) => p.p50)],
    ['95th percentile', fmtMs(cur.p95), rel(cur.p95, prev.p95), 'downGood', pts.map((p) => p.p95)],
    ['Rows returned', fmtN(cur.rows), rel(cur.rows, prev.rows), 'neutral', pts.map((p) => p.rows)],
  ];
  $('#tiles').replaceChildren(...tiles.map(([lab, val, delta, mode, spark, points]) => {
    const t = el('div', 'card tile'); t.append(el('div', 'lab', lab), el('div', 'val', val));
    let text = 'no earlier data'; const d = el('div', 'delta');
    if (delta != null && isFinite(delta)) {
      const up = delta > 0; text = (delta === 0 ? '= ' : up ? '▲ ' : '▼ ') + (points ? Math.abs(delta * 100).toFixed(1) + ' pts' : Math.abs(delta * 100).toFixed(0) + '%') + ' vs prior';
      if (mode === 'downGood' && delta !== 0) d.style.color = up ? 'var(--down-bad)' : 'var(--up-good)';
    }
    d.textContent = text; t.append(d, sparkline(spark.slice(-12))); return t;
  }));
  callsChart(pts); latChart(pts);
  dataTable('#callsTable', ['Period', 'Calls', 'Succeeded', 'Failed'], pts.map((p) => [bucketLabel(p.start, true), p.calls, p.calls - p.failed, p.failed]));
  dataTable('#latTable', ['Period', 'Median', '95th percentile'], pts.map((p) => [bucketLabel(p.start, true), fmtMs(p.p50), fmtMs(p.p95)]));
  const busy = $('#busy');
  if (!s.targets.length) busy.replaceChildren(el('div', 'muted', 'No calls in this period.'));
  else {
    const bmax = Math.max(...s.targets.map((b) => b.calls));
    busy.replaceChildren(...s.targets.flatMap((b) => {
      const cell = el('div', 'barcell'); cell.tabIndex = 0;
      const bar = el('div', 'bar'); bar.style.width = `calc((100% - 110px) * ${b.calls / bmax})`;
      const v = el('span', 'v', fmtN(b.calls)); if (b.failed) v.append(el('small', null, ' · ' + b.failed + ' failed'));
      cell.append(bar, v);
      const on = (e) => showTip(e, b.target, [[null, fmtN(b.calls), 'calls'], [null, fmtN(b.failed), 'failed']]);
      cell.addEventListener('pointermove', on); cell.addEventListener('focus', on); cell.addEventListener('pointerleave', hideTip); cell.addEventListener('blur', hideTip);
      return [el('div', 'name', b.target), cell];
    }));
  }
  const total = s.commands.reduce((a, c) => a + c.calls, 0);
  const cmds = s.commands.slice(0, 5).map((c) => [c.command, c.calls]);
  if (s.commands.length > 5) cmds.push(['Other', s.commands.slice(5).reduce((a, c) => a + c.calls, 0)]);
  const slot = ['--s1', '--s2', '--s3', '--s4', '--s5', '--s6'];
  $('#mix').replaceChildren(...cmds.map(([name, calls], i) => {
    const share = calls / total; const d = el('div'); d.style.flex = share; d.style.background = `var(${slot[i]})`; if (slot[i] === '--s4') d.style.color = '#0b0b0b';
    if (share >= 0.1) d.textContent = Math.round(share * 100) + '%';
    d.tabIndex = 0; const on = (e) => showTip(e, name, [[`var(${slot[i]})`, fmtN(calls), 'calls', 'rect'], [null, Math.round(share * 100) + '%', 'of all calls']]);
    d.addEventListener('pointermove', on); d.addEventListener('focus', on); d.addEventListener('pointerleave', hideTip); d.addEventListener('blur', hideTip);
    return d;
  }));
  $('#mixLegend').replaceChildren(...(total ? cmds.map(([name, calls], i) => { const sp = el('span'); const w = el('i', 'sw'); w.style.background = `var(${slot[i]})`; sp.append(w, document.createTextNode(name + (calls / total < 0.1 ? ' ' + Math.round(100 * calls / total) + '%' : ''))); return sp; }) : [el('span', null, 'No calls in this period.')]));
  $('#errSub').textContent = fmtN(cur.failed) + ' failed call' + (cur.failed === 1 ? '' : 's');
  const et = $('#errors'); et.replaceChildren();
  if (s.errors.length) {
    const hr = el('tr'); for (const h of ['Error', 'Calls', 'Targets', 'Last seen']) hr.append(el('th', null, h)); et.append(hr);
    for (const e of s.errors) { const tr = el('tr'); const c = el('td'); const oc = el('span', 'oc'); oc.append(statusIcon('failed'), el('code', null, e.code)); c.append(oc); tr.append(c, el('td', 'num', fmtN(e.calls)), el('td', 'num', e.targets), el('td', 'muted', agoMs(e.last))); et.append(tr); }
  }
  const rt = $('#recent'); rt.replaceChildren();
  if (!s.recent.length) { const cap = el('caption', 'muted', 'No calls in this period.'); cap.style.cssText = 'text-align:left;padding:6px'; rt.append(cap); }
  else {
    const h2 = el('tr'); for (const h of ['Time', 'Target', 'Command', 'Outcome', 'Duration', 'Rows']) h2.append(el('th', null, h)); rt.append(h2);
    for (const r of s.recent) {
      const tr = el('tr'); const oc = el('td'); const o = el('span', 'oc'); o.append(statusIcon(r.outcome === 'ok' ? 'ok' : 'failed'), document.createTextNode(r.outcome)); oc.append(o);
      const dc = el('td', 'num', fmtMs(r.duration)); if (cur.p95 != null && r.duration > cur.p95 && cur.calls >= 20) dc.append(el('span', 'tag', 'slow'));
      tr.append(el('td', 'muted', agoMs(r.started)), el('td', 'mono', r.database == null ? r.target || '—' : r.target + ' (DB ' + r.database + ')'), el('td', null, r.command), oc, dc, el('td', 'num', r.outcome === 'ok' ? fmtN(r.rows) : '—')); rt.append(tr);
    }
  }
}
function fillTargetFilter() {
  const sel = $('#fTarget'); const keep = act.target;
  sel.replaceChildren(new Option('All targets', ''), ...targets.map((t) => new Option(t.alias, t.alias)));
  if (keep && !targets.some((t) => t.alias === keep)) sel.append(new Option(keep, keep));
  sel.value = keep;
}
function initActivity() {
  $('#rangeSeg').replaceChildren(...[['24h', 'Last 24 h'], ['7d', '7 days'], ['30d', '30 days']].map(([v, l]) => {
    const b = el('button', null, l); b.setAttribute('aria-pressed', String(act.range === v));
    b.onclick = () => { act.range = v; for (const x of $('#rangeSeg').children) x.setAttribute('aria-pressed', String(x === b)); renderActivity(); };
    return b;
  }));
  $('#fTarget').onchange = (e) => { act.target = e.target.value; renderActivity(); };
  $('#fCommand').onchange = (e) => { act.command = e.target.value; renderActivity(); };
  $('#refresh').onclick = renderActivity;
  $('#clear').onclick = async () => { if (confirm('Clear all completed history on this computer?')) { try { await api('clear', {}); renderActivity(); } catch (err) { toast(err.message); } } };
  document.querySelectorAll('[data-table]').forEach((b) => (b.onclick = () => { const box = $('#' + b.dataset.table + 'Table'); box.hidden = !box.hidden; b.textContent = box.hidden ? 'Show data' : 'Hide data'; }));
}

// ---------- Use with an agent ----------
function renderAgent() {
  const on = targets.filter((t) => !t.disabled); const off = targets.length - on.length;
  $('#agentSees').textContent = `${on.length} connection${on.length === 1 ? ' is' : 's are'} available to agents.` + (off ? ` ${off} disabled connection${off === 1 ? ' is' : 's are'} hidden.` : '');
  const c = $('#envCounts'); c.replaceChildren();
  for (const env of ['production', 'beta', 'local']) {
    const n = on.filter((t) => t.environment === env).length; const ch = el('span', 'chip');
    ch.append(el('span', 'env ' + env, env === 'production' ? 'prod' : env), document.createTextNode(' ' + n + ' ' + env)); c.append(ch);
  }
  if (info) {
    $('#pCmd').textContent = info.launcher; $('#pData').textContent = info.data_dir; $('#pUrl').textContent = info.url;
    const r = info.remote?.enabled ? info.remote.url : null;
    for (const id of ['#pRemoteK', '#pRemote', '#pRemoteB']) $(id).hidden = !r;
    $('#pRemote').textContent = r ?? '';
  }
}
// Copies a box's text without the labels of the buttons inside it.
document.querySelectorAll('[data-copy]').forEach((b) => (b.onclick = () => { const copy = $('#' + b.dataset.copy).cloneNode(true); copy.querySelectorAll('button').forEach((x) => x.remove()); copyText(copy.textContent.trim()); }));

// Loads the instructions block shown on the agent page from the service (guide/agents.md).
async function loadSnippet() {
  try { $('#snippet').textContent = (await api('agent-snippet')).snippet; } catch { $('#snippet').textContent = 'Run db-work guide agents to see the block.'; }
}

// Builds the author credit one letter per span so each letter can lift in turn; clicking replays the wave.
function initCredit() {
  const a = $('#author');
  [...'Athar.M'].forEach((ch, i) => { const s = el('span', null, ch); s.style.setProperty('--i', i); s.setAttribute('aria-hidden', 'true'); a.append(s); });
  a.onclick = (e) => { e.preventDefault(); a.classList.remove('burst'); void a.offsetWidth; a.classList.add('burst'); };
}

// ---------- shell ----------
function renderHeader() {
  if (!info) return;
  $('#exportBtn').hidden = info.viewer === 'remote';
  $('#clear').hidden = info.viewer === 'remote';
  const parts = ['Running · v' + info.version];
  if (info.viewer === 'remote') parts.push('viewing from another computer · export only on the host computer');
  else if (info.remote?.enabled) parts.push(info.remote.listening ? 'Other computers: ' + info.remote.address : 'Access from other computers is waiting' + (info.remote.address ? ' for ' + info.remote.address : ''));
  $('#svcText').textContent = parts.join(' · ');
}
function page() {
  if (location.hash.startsWith('#code=')) history.replaceState(null, '', location.pathname);
  const name = ['#activity', '#agent'].includes(location.hash) ? location.hash.slice(1) : 'connections';
  closeOverlay();
  for (const id of ['connections', 'activity', 'agent']) $('#' + id).hidden = id !== name;
  document.querySelectorAll('[data-go]').forEach((b) => b.setAttribute('aria-selected', String(b.dataset.go === name)));
  if (name === 'activity') { fillTargetFilter(); renderActivity(); }
  if (name === 'agent') renderAgent();
  if (name === 'connections') renderConnections();
}
document.querySelectorAll('[data-go]').forEach((b) => (b.onclick = () => { location.hash = '#' + b.dataset.go; }));
root.dataset.theme = localStorage.getItem('dbw-theme') || (matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light');
$('#theme').onclick = () => { root.dataset.theme = root.dataset.theme === 'dark' ? 'light' : 'dark'; localStorage.setItem('dbw-theme', root.dataset.theme); if (!$('#activity').hidden) renderActivity(); };
window.addEventListener('hashchange', page);
let resizeTimer; window.addEventListener('resize', () => { clearTimeout(resizeTimer); resizeTimer = setTimeout(() => { if (!$('#activity').hidden) renderActivity(); }, 200); });
initConnections(); initActivity(); initCredit(); loadSnippet();
(async () => {
  try { [info] = await Promise.all([api('info'), loadTargets()]); banner(''); }
  catch (err) { banner('Cannot load connections: ' + err.message); }
  renderHeader(); page();
})();
