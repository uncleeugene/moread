// moread: the page. Plain JavaScript, no build step.
// Message text only ever reaches the page as text nodes (never innerHTML).
'use strict';

const $ = (sel) => document.querySelector(sel);
// Height of a list row: one line in the rows layout, two in columns.
let ROW_H = 28;
const MONTHS = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec'];

const state = {
    me: null,
    areas: [],
    areaId: 0,
    area: null,
    msgs: [],       // the area's messages, in order
    view: [],       // indexes into msgs after filtering
    sel: -1,        // position in view
    msg: null,      // the message shown
    loadToken: 0,
    showKludges: false,
    filter: '',
    areaCursor: 0,  // keyboard position in the area list
    composing: null,
    dirty: false,
    search: null,   // in search mode: { q, words, prevAreaId, limited, indexing }
    threaded: localStorage.getItem('moread-threads') === '1',
    tree: null,     // in thread view: for each view position, how to draw it
    collapsed: new Set(), // ids of the first messages of collapsed threads
    matched: [],    // indexes into msgs the filter lets through (collapsed threads too)
    picked: new Set(), // ids of the selected messages
    anchor: -1,     // view position a Shift range starts from
};

// ---- API --------------------------------------------------------------------

class HttpError extends Error {
    constructor(status, msg) { super(msg); this.status = status; }
}

async function api(path, opts = {}) {
    const o = { method: opts.method || 'GET', headers: { 'X-Moread': '1' }, credentials: 'same-origin' };
    if (opts.body !== undefined) {
        o.headers['Content-Type'] = 'application/json';
        o.body = JSON.stringify(opts.body);
    }
    const r = await fetch(path, o);
    let data = null;
    try { data = await r.json(); } catch (e) { /* empty */ }
    if (r.status === 401 && path !== '/api/login') {
        showLogin();
        throw new HttpError(401, 'login required');
    }
    if (!r.ok) throw new HttpError(r.status, (data && data.error) || r.statusText);
    return data;
}

function toast(text, err = false) {
    const t = $('#toast');
    t.textContent = text;
    t.classList.toggle('err', err);
    t.hidden = false;
    clearTimeout(toast.timer);
    toast.timer = setTimeout(() => { t.hidden = true; }, err ? 5000 : 2500);
}

function el(tag, cls, text) {
    const e = document.createElement(tag);
    if (cls) e.className = cls;
    if (text !== undefined) e.textContent = text;
    return e;
}

// ---- Dates ------------------------------------------------------------------

// The writer's own wall clock: FTN dates are local to the writer, so a
// message shows the time its author saw.
function wallClock(unix, tz) {
    if (!unix) return null;
    return new Date((unix + (tz || 0) * 60) * 1000);
}
const pad = (n) => String(n).padStart(2, '0');
function fmtFull(unix, tz) {
    const d = wallClock(unix, tz);
    if (!d) return '';
    let s = `${pad(d.getUTCDate())} ${MONTHS[d.getUTCMonth()]} ${String(d.getUTCFullYear()).slice(2)}  ${pad(d.getUTCHours())}:${pad(d.getUTCMinutes())}`;
    if (tz !== null && tz !== undefined) {
        const a = Math.abs(tz);
        s += ` ${tz < 0 ? '-' : '+'}${pad(Math.floor(a / 60))}${pad(a % 60)}`;
    }
    return s;
}
function fmtShort(unix, tz) {
    const d = wallClock(unix, tz);
    if (!d) return '';
    return `${pad(d.getUTCDate())} ${MONTHS[d.getUTCMonth()]} ${String(d.getUTCFullYear()).slice(2)} ${pad(d.getUTCHours())}:${pad(d.getUTCMinutes())}`;
}

const sameName = (a, b) => (a || '').trim().toLowerCase() === (b || '').trim().toLowerCase();

// ---- Login ------------------------------------------------------------------

async function showLogin() {
    stopEvents();
    $('#app').hidden = true;
    $('#login').hidden = false;
    // First start: no password yet, so set one up instead of logging in.
    let needed = false;
    try { needed = (await api('/api/setup')).needed; } catch (e) { /* show the login */ }
    $('#login-form').hidden = needed;
    $('#setup-form').hidden = !needed;
    if (needed) {
        $('#setup-code').focus();
    } else {
        $('#login-password').value = '';
        $('#login-password').focus();
    }
}

$('#setup-form').addEventListener('submit', async (e) => {
    e.preventDefault();
    $('#setup-error').textContent = '';
    if ($('#setup-password').value !== $('#setup-again').value) {
        $('#setup-error').textContent = 'The passwords differ.';
        $('#setup-again').select();
        return;
    }
    try {
        await api('/api/setup', { method: 'POST', body: { code: $('#setup-code').value, password: $('#setup-password').value } });
        $('#login').hidden = true;
        $('#setup-form').hidden = true;
        $('#login-form').hidden = false;
        start();
    } catch (err) {
        $('#setup-error').textContent = err.message;
        if (err.status === 409) showLogin(); // someone set it up meanwhile
    }
});

// ---- Reply in another area -------------------------------------------------

// pickArea asks for an area: type to filter, arrows and Enter to choose.
// It resolves with the area, or null when cancelled.
function pickArea(title, areas) {
    const dlg = $('#area-picker');
    const filter = $('#picker-filter');
    const list = $('#picker-list');
    $('#picker-title').textContent = title;
    let shown = [];
    let sel = 0;
    const draw = () => {
        const f = filter.value.trim().toLowerCase();
        shown = areas.filter((a) => !f || a.tag.toLowerCase().includes(f) || (a.description || '').toLowerCase().includes(f));
        sel = Math.min(sel, Math.max(0, shown.length - 1));
        list.replaceChildren(...shown.map((a, i) => {
            const row = el('div', i === sel ? 'sel' : '');
            row.dataset.i = i;
            row.append(el('span', null, a.tag), el('span', 'muted', a.description || ''));
            return row;
        }));
        const cur = list.children[sel];
        if (cur) cur.scrollIntoView({ block: 'nearest' });
    };
    return new Promise((resolve) => {
        let done = false;
        const finish = (a) => {
            if (done) return;
            done = true;
            filter.removeEventListener('input', onInput);
            filter.removeEventListener('keydown', onKey);
            list.removeEventListener('click', onClick);
            dlg.removeEventListener('close', onClose);
            if (dlg.open) dlg.close();
            resolve(a);
        };
        const onInput = () => { sel = 0; draw(); };
        const onKey = (e) => {
            if (e.key === 'ArrowDown') { sel = Math.min(shown.length - 1, sel + 1); draw(); e.preventDefault(); }
            else if (e.key === 'ArrowUp') { sel = Math.max(0, sel - 1); draw(); e.preventDefault(); }
            else if (e.key === 'Enter') { e.preventDefault(); if (shown[sel]) finish(shown[sel]); }
        };
        const onClick = (e) => { const r = e.target.closest('[data-i]'); if (r) finish(shown[Number(r.dataset.i)]); };
        const onClose = () => finish(null); // Esc
        filter.addEventListener('input', onInput);
        filter.addEventListener('keydown', onKey);
        list.addEventListener('click', onClick);
        dlg.addEventListener('close', onClose);
        filter.value = '';
        draw();
        dlg.showModal();
        filter.focus();
    });
}

// moveReply answers the shown message in another area (GoldED's
// move-reply): the reply says where the original was posted.
async function moveReply() {
    const m = state.msg;
    if (!m || state.composing) return;
    const areas = writableAreas().filter((a) => a.id !== m.area_id);
    const a = await pickArea(`Reply to ${m.from} in area…`, areas);
    if (a) await openCompose('reply', { areaId: a.id });
}

// ---- Change password --------------------------------------------------------

$('#btn-password').addEventListener('click', () => {
    $('#password-form').reset();
    $('#pw-error').textContent = '';
    $('#password-dialog').showModal();
    $('#pw-current').focus();
});
$('#pw-cancel').addEventListener('click', () => $('#password-dialog').close());
$('#password-form').addEventListener('submit', async (e) => {
    e.preventDefault();
    $('#pw-error').textContent = '';
    if ($('#pw-new').value !== $('#pw-again').value) {
        $('#pw-error').textContent = 'The new passwords differ.';
        $('#pw-again').select();
        return;
    }
    try {
        await api('/api/password', { method: 'POST', body: { current: $('#pw-current').value, new: $('#pw-new').value } });
        $('#password-dialog').close();
        toast('Password changed.');
    } catch (err) {
        $('#pw-error').textContent = err.message;
    }
});

$('#login-form').addEventListener('submit', async (e) => {
    e.preventDefault();
    $('#login-error').textContent = '';
    try {
        await api('/api/login', { method: 'POST', body: { password: $('#login-password').value } });
        $('#login').hidden = true;
        start();
    } catch (err) {
        $('#login-error').textContent = err.message;
        $('#login-password').select();
    }
});

$('#btn-logout').addEventListener('click', async () => {
    try { await api('/api/logout', { method: 'POST' }); } catch (e) { /* ignore */ }
    showLogin();
});

// ---- Areas ------------------------------------------------------------------

const KIND_ORDER = { netmail: 0, local: 1, echo: 2, bad: 3, dupe: 4 };

function areaGroups() {
    const groups = new Map();
    const sorted = [...state.areas].sort((a, b) =>
        (KIND_ORDER[a.kind] - KIND_ORDER[b.kind]) ||
        (a.group || '').localeCompare(b.group || '') ||
        a.tag.localeCompare(b.tag));
    for (const a of sorted) {
        let g;
        switch (a.kind) {
            case 'netmail': g = 'Netmail'; break;
            case 'local': g = 'Local'; break;
            case 'echo': g = a.group ? `Echomail · ${a.group}` : 'Echomail'; break;
            default: g = 'System';
        }
        if (!groups.has(g)) groups.set(g, []);
        groups.get(g).push(a);
    }
    return groups;
}

// The areas in the order they are shown (for keys).
function areaOrder() {
    return [...areaGroups().values()].flat();
}

function renderAreas() {
    const box = $('#areas');
    box.replaceChildren();
    const order = areaOrder();
    for (const [name, areas] of areaGroups()) {
        box.append(el('div', 'area-group', name));
        for (const a of areas) {
            const row = el('div', 'area');
            row.dataset.id = a.id;
            row.title = a.description ? `${a.tag}: ${a.description}` : a.tag;
            if (a.unread > 0) row.classList.add('unread');
            if (a.id === state.areaId) row.classList.add('sel');
            if (order[state.areaCursor] && order[state.areaCursor].id === a.id && document.activeElement === box) {
                row.classList.add('sel');
            }
            row.append(el('span', 'tag', a.tag));
            if (a.unread > 0) row.append(el('span', 'badge', String(a.unread)));
            else row.append(el('span', 'count', a.count ? String(a.count) : ''));
            box.append(row);
        }
    }
    const n = totalUnread();
    document.title = n ? `(${n}) moread` : 'moread';
    updateUnreadHints();
}

// The unread areas out of sight above and below the visible part of the
// area list, for the hints at its edges.
function hiddenUnread() {
    const box = $('#areas');
    const view = box.getBoundingClientRect();
    const up = [], down = [];
    for (const row of box.querySelectorAll('.area.unread')) {
        const r = row.getBoundingClientRect();
        const mid = (r.top + r.bottom) / 2;
        if (mid < view.top) up.push(row);
        else if (mid > view.bottom) down.push(row);
    }
    return { up, down };
}

function updateUnreadHints() {
    const { up, down } = hiddenUnread();
    const say = (b, rows, arrow) => {
        b.hidden = rows.length === 0;
        const n = rows.reduce((k, r) => k + Number((r.querySelector('.badge') || {}).textContent || 0), 0);
        b.textContent = `${arrow} ${rows.length} area${rows.length === 1 ? '' : 's'} with unread (${n})`;
    };
    say($('#areas-up'), up, '▲');
    say($('#areas-down'), down, '▼');
}

$('#areas').addEventListener('scroll', () => requestAnimationFrame(updateUnreadHints));
window.addEventListener('resize', () => updateUnreadHints());
// A hint scrolls to the nearest unread area it counts.
$('#areas-up').addEventListener('click', () => {
    const { up } = hiddenUnread();
    if (up.length) up[up.length - 1].scrollIntoView({ block: 'center' });
});
$('#areas-down').addEventListener('click', () => {
    const { down } = hiddenUnread();
    if (down.length) down[0].scrollIntoView({ block: 'center' });
});

$('#areas').addEventListener('click', (e) => {
    const row = e.target.closest('.area');
    if (!row) return;
    openArea(Number(row.dataset.id));
    $('#sidebar').classList.remove('open');
});

async function loadAreas() {
    state.areas = await api('/api/areas');
    renderAreas();
}

function areaById(id) { return state.areas.find((a) => a.id === id); }

// ---- Message list -------------------------------------------------------------

function applyFilter() {
    const f = state.filter.trim().toLowerCase();
    const idx = [];
    state.msgs.forEach((m, i) => {
        if (!f || m.from.toLowerCase().includes(f) || m.to.toLowerCase().includes(f) || m.subject.toLowerCase().includes(f)) {
            idx.push(i);
        }
    });
    state.matched = idx;
    if (threadsOn()) {
        buildThreads(idx);
    } else {
        state.view = idx;
        state.tree = null;
    }
    $('#list-empty').hidden = state.view.length > 0;
    $('#list-spacer').style.height = `${state.view.length * ROW_H}px`;
}

// ---- Threads ------------------------------------------------------------------

function threadsOn() { return state.threaded && !state.search; }

const MAX_DEPTH = 12; // deeper replies are drawn at this depth

// buildThreads puts the messages (indexes into msgs, in id order) into
// thread order: each reply under the one it answers, threads ordered by
// their newest message, newest last. A reply whose original is not in the
// list starts a thread of its own; so does a message in a REPLY loop.
function buildThreads(idx) {
    const msgs = state.msgs;
    const pos = new Map();
    for (const i of idx) pos.set(msgs[i].id, i);
    const kids = new Map();
    const parent = new Map();
    for (const i of idx) {
        const p = msgs[i].reply_to ? pos.get(msgs[i].reply_to) : undefined;
        if (p !== undefined && p !== i) {
            if (!kids.has(p)) kids.set(p, []);
            kids.get(p).push(i);
            parent.set(i, p);
        }
    }
    // Roots: no parent here, or caught in a loop (walking up never ends).
    const rootOf = new Map();
    const roots = [];
    for (const i of idx) {
        let r = i;
        const seen = new Set([i]);
        while (parent.has(r) && !seen.has(parent.get(r))) {
            r = parent.get(r);
            seen.add(r);
        }
        if (parent.has(r)) parent.delete(r); // a loop: cut it here
        rootOf.set(i, r);
    }
    for (const i of idx) if (rootOf.get(i) === i) roots.push(i);

    // Each thread's size, unread count and newest message.
    const info = new Map();
    for (const r of roots) info.set(r, { newest: r, size: 0, unread: 0 });
    for (const i of idx) {
        const t = info.get(rootOf.get(i));
        t.size++;
        if (!msgs[i].read) t.unread++;
        if (i > t.newest) t.newest = i;
    }
    roots.sort((a, b) => info.get(a).newest - info.get(b).newest || a - b);

    state.view = [];
    state.tree = [];
    for (const r of roots) {
        const t = info.get(r);
        const collapsed = state.collapsed.has(msgs[r].id) && t.size > 1;
        // Depth-first, children in id order; guides[k] tells whether
        // level k still has siblings below (draw │).
        const stack = [{ i: r, depth: 0, guides: [], last: true }];
        while (stack.length) {
            const n = stack.pop();
            let prefix = '';
            if (n.depth > 0) {
                const g = n.guides.slice(1).map((more) => (more ? '│ ' : '  '));
                prefix = (g.length > MAX_DEPTH - 1 ? '· ' + g.slice(-(MAX_DEPTH - 2)).join('') : g.join('')) + (n.last ? '└ ' : '├ ');
            }
            state.view.push(n.i);
            state.tree.push({
                prefix, root: n.depth === 0, rootId: msgs[r].id,
                size: t.size, unread: t.unread, collapsed,
            });
            if (collapsed) break;
            // Children still linked here (a cut loop edge is not).
            const live = (kids.get(n.i) || []).filter((c) => parent.get(c) === n.i);
            for (let k = live.length - 1; k >= 0; k--) {
                stack.push({ i: live[k], depth: n.depth + 1, guides: [...n.guides, !n.last], last: k === live.length - 1 });
            }
        }
    }
}

// relist rebuilds the list keeping the shown message selected.
function relist() {
    const id = state.msg && state.msg.id;
    applyFilter();
    state.sel = state.view.findIndex((i) => state.msgs[i].id === id);
    if (state.sel >= 0) ensureVisible(state.sel);
    renderList();
    updateStatus();
}

function setThreads(on) {
    state.threaded = on;
    localStorage.setItem('moread-threads', on ? '1' : '0');
    $('#btn-threads').setAttribute('aria-pressed', String(on));
    relist();
}

function toggleThread(rootId) {
    if (!threadsOn()) return;
    if (state.collapsed.has(rootId)) state.collapsed.delete(rootId);
    else state.collapsed.add(rootId);
    // Collapsing the thread you are in moves you to its first message.
    const cur = state.sel >= 0 && state.tree[state.sel];
    if (cur && cur.rootId === rootId && state.collapsed.has(rootId) && state.msg && state.msg.id !== rootId) {
        applyFilter();
        const v = state.view.findIndex((i) => state.msgs[i].id === rootId);
        if (v >= 0) { select(v); return; }
    }
    relist();
}

$('#btn-threads').setAttribute('aria-pressed', String(state.threaded));
$('#btn-threads').addEventListener('click', () => { setThreads(!state.threaded); $('#btn-threads').blur(); });

function renderList() {
    const list = $('#list');
    const rows = $('#list-rows');
    const first = Math.max(0, Math.floor(list.scrollTop / ROW_H) - 5);
    const last = Math.min(state.view.length, Math.ceil((list.scrollTop + list.clientHeight) / ROW_H) + 5);
    rows.style.transform = `translateY(${first * ROW_H}px)`;
    const frag = document.createDocumentFragment();
    for (let v = first; v < last; v++) {
        const i = state.view[v];
        const m = state.msgs[i];
        const row = el('div', 'row');
        row.dataset.v = v;
        if (!m.read) row.classList.add('unread');
        if (v === state.sel) row.classList.add('sel');
        if (state.picked.has(m.id)) row.classList.add('picked');
        if (state.me && sameName(m.to, state.me.name)) row.classList.add('tome');
        const num = el('span', 'c-num');
        if (m.marked) num.append(el('span', 'mk', '★ '));
        num.append(document.createTextNode(String(i + 1)));
        const subj = el('span', 'c-subj');
        if (m.unsent) subj.append(el('span', 'tag-unsent', 'outbox'));
        const t = state.tree && state.tree[v];
        if (t) {
            if (t.prefix) subj.append(el('span', 'tree', t.prefix));
            if (t.root && t.size > 1) {
                const tw = el('span', 'tw', t.collapsed ? '▸ ' : '▾ ');
                tw.dataset.root = t.rootId;
                tw.title = t.collapsed ? 'Expand the thread (X)' : 'Collapse the thread (X)';
                subj.append(tw);
            } else if (t.root) {
                subj.append(el('span', 'tree', '  '));
            }
        }
        if (m.unsent) subj.append(el('span', 'tag-unsent', 'outbox'));
        if (m.area_tag) subj.append(el('span', 'tag-area', m.area_tag));
        subj.append(document.createTextNode(m.subject));
        if (t && t.collapsed) {
            subj.append(el('span', 'tcount', `${t.size} messages${t.unread ? `, ${t.unread} unread` : ''}`));
        }
        row.append(num, el('span', 'c-from', m.from), el('span', 'c-to', m.to), subj, el('span', 'c-date', fmtShort(m.date, m.tz)));
        row.title = m.snippet ? `${m.subject}\n\n${m.snippet}` : m.subject;
        frag.append(row);
    }
    rows.replaceChildren(frag);
}

$('#list').addEventListener('scroll', () => requestAnimationFrame(renderList));
window.addEventListener('resize', () => renderList());
$('#list-rows').addEventListener('click', (e) => {
    const tw = e.target.closest('.tw');
    if (tw) { toggleThread(Number(tw.dataset.root)); return; }
    const row = e.target.closest('.row');
    if (!row) return;
    const v = Number(row.dataset.v);
    if (e.ctrlKey || e.metaKey) {
        // Ctrl/Cmd+click: add it to the selection or take it out (with
        // the message shown, when the selection starts).
        const id = state.msgs[state.view[v]].id;
        if (state.picked.size === 0 && state.sel >= 0 && state.sel !== v) pick(state.sel, true);
        pick(v, !state.picked.has(id));
        state.anchor = v;
        showPicked();
        return;
    }
    if (e.shiftKey) {
        pickRange(state.anchor >= 0 ? state.anchor : Math.max(0, state.sel), v);
        select(v);
        return;
    }
    if (state.picked.size) clearPicked();
    state.anchor = v;
    select(v);
});

// ---- Selecting several messages ----------------------------------------------

function pick(v, on) {
    const m = state.msgs[state.view[v]];
    if (!m) return;
    if (on) state.picked.add(m.id);
    else state.picked.delete(m.id);
}

// pickRange selects the messages from view position a to b; the earlier
// selection stays.
function pickRange(a, b) {
    const [lo, hi] = a < b ? [a, b] : [b, a];
    for (let v = lo; v <= hi; v++) pick(v, true);
    showPicked();
}

function clearPicked() {
    state.picked.clear();
    state.anchor = state.sel;
    showPicked();
}

// pickedIds are the selected messages, in list order.
function pickedIds() {
    return state.msgs.filter((m) => state.picked.has(m.id)).map((m) => m.id);
}

function showPicked() {
    // Only what the list still has can stay selected.
    if (state.picked.size) {
        const have = new Set(state.msgs.map((m) => m.id));
        for (const id of state.picked) if (!have.has(id)) state.picked.delete(id);
    }
    const n = state.picked.size;
    $('#pick-bar').hidden = n === 0;
    $('#pick-count').textContent = `${n} selected`;
    renderList();
    updateStatus();
}

// pickAll selects every message the filter lets through, those in
// collapsed threads too.
function pickAll() {
    for (const i of state.matched) state.picked.add(state.msgs[i].id);
    showPicked();
    toast(`${state.picked.size} selected. Del deletes them, Esc clears.`);
}

// pickSender selects every message shown from the sender of the one
// you are on.
function pickSender() {
    const cur = state.sel >= 0 && state.msgs[state.view[state.sel]];
    if (!cur) return;
    for (const i of state.matched) {
        const m = state.msgs[i];
        if (m.from === cur.from) state.picked.add(m.id);
    }
    showPicked();
}

// Requests in parts, so a very big selection does not hit the server's
// limit and the page can say how far it got.
const BATCH = 2000;

async function flagPicked(body) {
    const ids = pickedIds();
    for (let k = 0; k < ids.length; k += BATCH) {
        await api('/api/messages/flags', { method: 'POST', body: { ids: ids.slice(k, k + BATCH), ...body } });
    }
    for (const m of state.msgs) {
        if (!state.picked.has(m.id)) continue;
        if (body.read !== undefined) m.read = body.read;
        if (body.marked !== undefined) m.marked = body.marked;
    }
    await loadAreas();
    renderList();
    updateStatus();
    toast(`${ids.length} marked ${body.read ? 'read' : 'unread'}`);
}

// deleteMessages deletes, after asking, the selected messages or the one
// shown.
async function deleteMessages() {
    let ids;
    let question;
    if (state.picked.size) {
        ids = pickedIds();
        const local = state.msgs.filter((m) => state.picked.has(m.id) && m.unsent).length;
        question = `Delete ${ids.length} selected message${ids.length === 1 ? '' : 's'}?` +
            (local ? ` ${local} of them have not been sent yet.` : '') + ' This cannot be undone.';
    } else {
        const m = state.msg;
        if (!m) return;
        ids = [m.id];
        question = m.state === 'local'
            ? 'Delete this message? It has not been sent yet.'
            : `Delete this message from ${m.from}? This cannot be undone.`;
    }
    if (!confirm(question)) return;
    // Where to go next: the first message after the current one that stays.
    const gone = new Set(ids);
    let nextId = 0;
    for (let v = Math.max(0, state.sel); v < state.view.length && !nextId; v++) {
        const id = state.msgs[state.view[v]].id;
        if (!gone.has(id)) nextId = id;
    }
    for (let v = state.sel - 1; v >= 0 && !nextId; v--) {
        const id = state.msgs[state.view[v]].id;
        if (!gone.has(id)) nextId = id;
    }
    let deleted = 0;
    try {
        for (let k = 0; k < ids.length; k += BATCH) {
            if (ids.length > BATCH) toast(`Deleting… ${k} of ${ids.length}`);
            const r = await api('/api/messages/delete', { method: 'POST', body: { ids: ids.slice(k, k + BATCH) } });
            deleted += r.deleted;
        }
    } finally {
        state.picked.clear();
        state.anchor = -1;
        $('#pick-bar').hidden = true;
        state.msgs = state.msgs.filter((m) => !gone.has(m.id));
        if (state.msg && gone.has(state.msg.id)) state.msg = null;
        await loadAreas();
        if (state.search) {
            applyFilter();
            const v = state.view.findIndex((i) => state.msgs[i].id === nextId);
            if (v >= 0) await select(v);
            else { state.sel = -1; renderList(); showEmptyView(); }
        } else {
            await openArea(state.areaId, { keepFilter: true, selectId: nextId });
        }
    }
    toast(deleted === 1 ? 'Deleted' : `${deleted} messages deleted`);
}

$('#pick-bar').addEventListener('click', (e) => {
    const b = e.target.closest('button[data-pick]');
    if (!b) return;
    b.blur();
    switch (b.dataset.pick) {
        case 'read': run(() => flagPicked({ read: true })); break;
        case 'unread': run(() => flagPicked({ read: false })); break;
        case 'sender': pickSender(); break;
        case 'delete': run(deleteMessages); break;
        case 'clear': clearPicked(); break;
    }
});

function ensureVisible(v) {
    const list = $('#list');
    const top = v * ROW_H;
    if (top < list.scrollTop) list.scrollTop = top;
    else if (top + ROW_H > list.scrollTop + list.clientHeight) list.scrollTop = top + ROW_H - list.clientHeight;
}

async function openArea(id, opts = {}) {
    const data = await api(`/api/areas/${id}/messages`);
    const wasSearch = !!state.search;
    state.search = null;
    const changed = state.areaId !== id || wasSearch;
    state.areaId = id;
    state.area = data.area;
    state.msgs = data.messages;
    const order = areaOrder();
    state.areaCursor = Math.max(0, order.findIndex((a) => a.id === id));
    // Keep the area's counts in step with what the list says.
    const a = areaById(id);
    if (a) Object.assign(a, data.area);
    renderAreas();
    const cur = $(`#areas .area[data-id="${id}"]`);
    if (cur) {
        // Twice: the hints at the list's edges may come or go with the
        // scroll and cover it.
        cur.scrollIntoView({ block: 'nearest' });
        updateUnreadHints();
        cur.scrollIntoView({ block: 'nearest' });
    }
    $('#crumb-area').textContent = data.area.tag;
    $('#crumb-desc').textContent = data.area.description || '';
    if (changed) {
        state.collapsed.clear();
        state.picked.clear();
        state.anchor = -1;
        $('#pick-bar').hidden = true;
    }
    if (changed && !opts.keepFilter) {
        state.filter = '';
        $('#filter').value = '';
    }
    applyFilter();

    // Where to open: the message asked for, else the first unread after
    // the last-read one, else the last-read one, else the newest.
    let target = -1;
    const findV = (pred) => state.view.findIndex((i) => pred(state.msgs[i]));
    if (opts.selectId) target = findV((m) => m.id === opts.selectId);
    if (target < 0 && opts.keep && state.msg) target = findV((m) => m.id === state.msg.id);
    if (target < 0) target = findV((m) => !m.read && m.id > data.area.last_id);
    if (target < 0) target = findV((m) => !m.read);
    if (target < 0 && data.area.last_id) target = findV((m) => m.id === data.area.last_id);
    if (target < 0) target = state.view.length - 1;

    if (changed) $('#list').scrollTop = 0;
    if (target >= 0) {
        const reload = !(opts.keep && state.msg && state.msgs[state.view[target]].id === state.msg.id);
        await select(target, { reload });
    } else {
        state.sel = -1;
        state.msg = null;
        renderList();
        showEmptyView();
    }
    updateStatus();
}

async function select(v, opts = {}) {
    if (v < 0 || v >= state.view.length) return;
    if (state.composing) return;
    state.sel = v;
    ensureVisible(v);
    renderList();
    if (opts.reload === false) return;
    await loadMessage(state.msgs[state.view[v]].id);
}

// ---- One message --------------------------------------------------------------

const ATTR_NAMES = [
    [0x0001, 'Pvt'], [0x0002, 'Crash'], [0x0004, 'Rcvd'], [0x0008, 'Sent'], [0x0010, 'File'],
    [0x0080, 'K/S'], [0x0100, 'Local'], [0x0200, 'Hold'], [0x0800, 'FReq'], [0x1000, 'RRq'],
];

function showEmptyView() {
    $('#view').hidden = true;
    $('#view-empty').hidden = false;
}

async function loadMessage(id, cs = '') {
    const token = ++state.loadToken;
    const m = await api(`/api/messages/${id}${cs ? '?charset=' + encodeURIComponent(cs) : ''}`);
    if (token !== state.loadToken) return; // a newer choice won
    m.viewCs = cs; // chosen by hand for this message only; '' is Auto
    state.msg = m;
    renderMessage(m);
    if (!m.read) {
        try {
            await api(`/api/messages/${id}/read`, { method: 'POST' });
            const row = state.msgs.find((x) => x.id === id);
            if (row && !row.read) {
                row.read = true;
                const a = areaById(m.area_id);
                if (a && a.unread > 0) a.unread--;
                renderAreas();
                renderList();
            }
        } catch (e) { /* not fatal */ }
    }
    updateStatus();
}

const URL_RE = /\b(https?:\/\/[^\s<>"')\]]+[^\s<>"')\].,;:!?])/g;

function appendLinked(parent, text) {
    let last = 0;
    for (const match of text.matchAll(URL_RE)) {
        if (match.index > last) appendMarked(parent, text.slice(last, match.index));
        const a = el('a', null, match[0]);
        a.href = match[0];
        a.target = '_blank';
        a.rel = 'noopener noreferrer';
        parent.append(a);
        last = match.index + match[0].length;
    }
    if (last < text.length) appendMarked(parent, text.slice(last));
}

function renderMessage(m) {
    $('#view-empty').hidden = true;
    $('#compose').hidden = true;
    $('#view').hidden = false;

    const v = state.sel;
    $('#v-pos').textContent = v >= 0 ? `Msg ${state.view[v] + 1} of ${state.msgs.length}` : '';
    const attrs = $('#v-attrs');
    attrs.replaceChildren();
    if (m.state === 'local') attrs.append(el('span', 'attr', 'Unsent'));
    for (const [bit, name] of ATTR_NAMES) if (m.attr & bit) attrs.append(el('span', 'attr', name));

    $('#v-from').textContent = m.from;
    $('#v-faddr').textContent = m.orig_addr || '';
    $('#v-to').textContent = m.to;
    $('#v-taddr').textContent = m.dest_addr || '';
    $('#v-subj').textContent = m.subject;
    $('#v-date').textContent = fmtFull(m.date, m.tz);
    $('#v-date').title = m.arrived ? `Arrived ${new Date(m.arrived * 1000).toLocaleString()}` : '';
    $('#btn-mark').textContent = m.marked ? '★' : '☆';
    $('#btn-mark').classList.toggle('on', m.marked);
    $('#btn-edit').hidden = m.state !== 'local';
    fillCharsets($('#v-cs'), `Auto (${m.auto_as})`, m.viewCs);

    const thread = $('#v-thread');
    thread.replaceChildren();
    if (m.reply_to) {
        const a = el('a', null, '↑ in reply to an earlier message');
        a.dataset.goto = m.reply_to;
        const parent = state.msgs.findIndex((x) => x.id === m.reply_to);
        if (parent >= 0) a.textContent = `↑ in reply to #${parent + 1} from ${state.msgs[parent].from}`;
        thread.append(a);
    }
    m.replies.forEach((id, n) => {
        const idx = state.msgs.findIndex((x) => x.id === id);
        const a = el('a', null, idx >= 0 ? `↓ reply #${idx + 1} from ${state.msgs[idx].from}` : `↓ reply ${n + 1}`);
        a.dataset.goto = id;
        thread.append(a);
    });

    const note = $('#v-note');
    note.hidden = !m.reason;
    note.textContent = m.reason ? `${m.orig_area ? m.orig_area + ': ' : ''}${m.reason}` : '';

    const body = $('#v-body');
    body.classList.toggle('hide-kludges', !state.showKludges);
    const frag = document.createDocumentFragment();
    for (const l of m.lines) {
        const span = el('span', `ln k-${l.k}${l.q ? ' q' + Math.min(4, ((l.q - 1) % 4) + 1) : ''}`);
        if (l.k === 'kludge') span.textContent = '@' + l.t;
        else if (l.k === 'body' || l.k === 'quote') appendLinked(span, l.t);
        else span.textContent = l.t;
        frag.append(span);
    }
    body.replaceChildren(frag);
    body.scrollTop = 0;
}

// fillCharsets fills a charset picker: first the default ('' value),
// labelled, then every charset the server knows.
function fillCharsets(sel, label, value) {
    const first = el('option', null, label);
    first.value = '';
    sel.replaceChildren(first, ...(state.me.charsets || []).map((c) => {
        const o = el('option', null, c);
        o.value = c;
        return o;
    }));
    sel.value = value || '';
    sel.classList.toggle('on', !!value);
}

$('#v-cs').addEventListener('change', () => {
    const m = state.msg;
    if (!m) return;
    run(() => loadMessage(m.id, $('#v-cs').value));
    $('#v-body').focus();
});

$('#v-thread').addEventListener('click', (e) => {
    const a = e.target.closest('a[data-goto]');
    if (a) gotoMessage(Number(a.dataset.goto));
});

async function gotoMessage(id) {
    let v = state.view.findIndex((i) => state.msgs[i].id === id);
    if (v < 0 && state.filter) {
        state.filter = '';
        $('#filter').value = '';
        applyFilter();
        v = state.view.findIndex((i) => state.msgs[i].id === id);
    }
    if (v < 0 && state.collapsed.size && state.msgs.some((m) => m.id === id)) {
        state.collapsed.clear();
        applyFilter();
        v = state.view.findIndex((i) => state.msgs[i].id === id);
    }
    if (v >= 0) return select(v);
    // In another area (or a search result list): open that area at it.
    try {
        const m = await api(`/api/messages/${id}`);
        await openArea(m.area_id, { selectId: id });
    } catch (e) {
        toast(e.status === 404 ? 'That message is no longer in the base.' : e.message, true);
    }
}

// ---- Search across all areas ---------------------------------------------------

async function runSearch(q) {
    if (!state.me.search) { toast('Search is turned off on this server.'); return; }
    const r = await api(`/api/search?q=${encodeURIComponent(q)}`);
    const prevAreaId = state.search ? state.search.prevAreaId : state.areaId;
    state.search = { q, words: r.words, prevAreaId, limited: r.limited, indexing: r.indexing };
    state.areaId = 0;
    state.area = { id: 0, tag: 'Search', description: '', last_id: 0 };
    state.msgs = r.results;
    state.filter = '';
    applyFilter();
    renderAreas();
    const n = `${r.results.length}${r.limited ? '+' : ''}`;
    $('#crumb-area').textContent = 'Search';
    $('#crumb-desc').textContent = `${n} found for ${q}${r.indexing ? ' (the index is still being built)' : ''}`;
    $('#list').scrollTop = 0;
    if (state.view.length) {
        await select(0);
    } else {
        state.sel = -1;
        state.msg = null;
        renderList();
        showEmptyView();
        toast('Nothing found.');
    }
    $('#list').focus();
    updateStatus();
}

function exitSearch() {
    if (!state.search) return;
    const prev = state.search.prevAreaId;
    $('#filter').value = '';
    run(() => (prev ? openArea(prev) : start()));
}

// appendMarked adds text, marking the searched words where they begin a
// word, as the search matched them.
function appendMarked(parent, text) {
    const words = state.search && state.search.words;
    if (!words || !words.length) { parent.append(document.createTextNode(text)); return; }
    if (!appendMarked.re || appendMarked.words !== words) {
        const esc = words.map((w) => w.replace(/[.*+?^${}()|[\]\\]/g, '\\$&'));
        appendMarked.re = new RegExp(`(?<![\\p{L}\\p{N}])(?:${esc.join('|')})`, 'giu');
        appendMarked.words = words;
    }
    let last = 0;
    for (const m of text.matchAll(appendMarked.re)) {
        if (m.index > last) parent.append(document.createTextNode(text.slice(last, m.index)));
        parent.append(el('mark', null, m[0]));
        last = m.index + m[0].length;
    }
    if (last < text.length) parent.append(document.createTextNode(text.slice(last)));
}

// ---- Actions on a message -------------------------------------------------------

async function toggleMark() {
    const m = state.msg;
    if (!m) return;
    await api(`/api/messages/${m.id}/flags`, { method: 'POST', body: { marked: !m.marked } });
    m.marked = !m.marked;
    const row = state.msgs.find((x) => x.id === m.id);
    if (row) row.marked = m.marked;
    $('#btn-mark').textContent = m.marked ? '★' : '☆';
    $('#btn-mark').classList.toggle('on', m.marked);
    renderList();
}

async function markUnread() {
    const m = state.msg;
    if (!m) return;
    await api(`/api/messages/${m.id}/flags`, { method: 'POST', body: { read: false } });
    const row = state.msgs.find((x) => x.id === m.id);
    if (row && row.read) {
        row.read = false;
        const a = areaById(m.area_id);
        if (a) a.unread++;
    }
    renderList();
    renderAreas();
    toast('Marked unread');
}

async function catchUp() {
    if (!state.areaId) return;
    if (!confirm(`Mark every message in ${state.area.tag} as read?`)) return;
    await api(`/api/areas/${state.areaId}/read`, { method: 'POST' });
    await loadAreas();
    await openArea(state.areaId, { keep: true });
}

function toggleKludges() {
    state.showKludges = !state.showKludges;
    $('#v-body').classList.toggle('hide-kludges', !state.showKludges);
}

function nextUnread() {
    for (let v = state.sel + 1; v < state.view.length; v++) {
        if (!state.msgs[state.view[v]].read) return select(v);
    }
    const next = nextAreaWithUnread(1, false);
    toast(next ? `No more unread here. Shift+] goes to ${next.tag}.` : 'No more unread mail.');
}

// nextArea opens the area before or after this one in the list.
function nextArea(dir) {
    const order = areaOrder();
    const cur = order.findIndex((a) => a.id === state.areaId);
    const a = order[cur + dir];
    if (!a) { toast(dir > 0 ? 'This is the last area.' : 'This is the first area.'); return; }
    run(() => openArea(a.id));
    state.areaCursor = cur + dir;
    scrollAreaCursor();
}

function nextAreaWithUnread(dir, open = true) {
    const order = areaOrder();
    const cur = order.findIndex((a) => a.id === state.areaId);
    for (let k = 1; k <= order.length; k++) {
        const a = order[(cur + dir * k + order.length * 2) % order.length];
        if (a.unread > 0 && a.id !== state.areaId) {
            if (open) openArea(a.id);
            return a;
        }
    }
    if (open) toast('No other area has unread mail.');
    return null;
}

document.querySelector('.msg-toolbar').addEventListener('click', (e) => {
    const b = e.target.closest('button[data-act]');
    if (!b) return;
    const act = b.dataset.act;
    run(() => {
        switch (act) {
            case 'reply': return openCompose('reply');
            case 'netreply': return openCompose('reply', { netmail: true });
            case 'movereply': return moveReply();
            case 'forward': return openCompose('forward');
            case 'mark': return toggleMark();
            case 'kludges': return toggleKludges();
            case 'delete': return deleteMessages();
            case 'edit': return openCompose('edit');
        }
    });
});

// run reports failures of an action.
async function run(fn) {
    try { await fn(); } catch (e) { if (e.status !== 401) toast(e.message, true); }
}

// ---- Compose -----------------------------------------------------------------

function writableAreas() {
    return areaOrder().filter((a) => !a.read_only && (a.kind === 'echo' || a.kind === 'local' || a.kind === 'netmail'));
}

function setComposeArea(area, keepAddr) {
    const f = $('#compose');
    const netmail = area.kind === 'netmail';
    f.classList.toggle('is-netmail', netmail);
    if (!keepAddr) $('#c-faddr').value = area.aka || state.me.addresses[0] || '';
    $('#c-oaddr').textContent = `(${$('#c-faddr').value})`;
    if (!netmail && !$('#c-to').value.trim()) $('#c-to').value = 'All';
}

async function openCompose(mode, opts = {}) {
    if (state.composing) return;
    if (mode === 'edit' && (!state.msg || state.msg.state !== 'local')) {
        toast('Only messages that have not been sent yet can be changed.');
        return;
    }
    const q = new URLSearchParams({ mode });
    if (mode !== 'new') {
        if (!state.msg) return;
        q.set('orig', state.msg.id);
        if (state.msg.viewCs) q.set('charset', state.msg.viewCs);
    }
    if (opts.netmail) q.set('netmail', '1');
    else {
        // In search results there is no current area: use the shown
        // message's, else the first you can write in.
        const areaId = opts.areaId || state.areaId || (state.msg && state.msg.area_id) || (writableAreas()[0] || {}).id;
        if (areaId) q.set('area', areaId);
    }

    // An area you cannot write in (bad, dupe, read-only): start in netmail
    // for a reply, or in the first writable area.
    let cur = areaById(Number(q.get('area')));
    if (cur && !writableAreas().some((a) => a.id === cur.id)) {
        const w = mode === 'reply' ? writableAreas().find((a) => a.kind === 'netmail') : writableAreas()[0];
        if (!w) { toast('There is no area you can write in.', true); return; }
        q.set('area', w.id);
    }
    const d = mode === 'edit'
        ? await api(`/api/messages/${state.msg.id}/edit`)
        : await api(`/api/draft?${q}`);
    state.composing = d;

    const areaSel = $('#c-area');
    areaSel.replaceChildren();
    for (const a of writableAreas()) {
        const o = el('option', null, a.tag);
        o.value = a.id;
        areaSel.append(o);
    }
    areaSel.value = d.area_id;
    areaSel.disabled = mode === 'edit'; // a message cannot change its area
    const faddr = $('#c-faddr');
    faddr.replaceChildren();
    for (const a of d.addresses) {
        const o = el('option', null, a);
        o.value = a;
        faddr.append(o);
    }
    faddr.value = d.from_addr;

    $('#c-title').textContent = { new: 'New message', reply: 'Reply', forward: 'Forward', edit: 'Edit unsent message' }[mode] || 'Message';
    $('#c-from').value = d.from;
    $('#c-to').value = d.to;
    $('#c-taddr').value = d.to_addr || '';
    $('#c-subj').value = d.subject;
    $('#c-origin').value = d.origin;
    $('#c-tear').textContent = `moread ${state.me.version}`;
    $('#c-body').value = d.body;
    $('#c-pvt').checked = d.private;
    $('#c-crash').checked = d.crash;
    $('#c-hold').checked = d.hold;
    $('#c-ks').checked = d.kill_sent;
    composeCharsets(d.charset);
    $('#c-node').textContent = '';
    $('#c-suggest').hidden = true;
    setComposeArea(areaById(d.area_id) || { kind: d.netmail ? 'netmail' : 'echo', aka: d.from_addr }, true);
    if (d.to_addr) lookupNode(d.to_addr);

    $('#view').hidden = true;
    $('#view-empty').hidden = true;
    $('#compose').hidden = false;
    state.dirty = false;

    const body = $('#c-body');
    if (d.netmail && !d.to_addr) $('#c-to').focus();
    else if (mode === 'new' && !d.netmail) $('#c-subj').focus();
    else if (mode === 'forward') $('#c-to').select();
    else if (mode === 'edit') { body.focus(); body.setSelectionRange(0, 0); body.scrollTop = 0; }
    else {
        body.focus();
        let pos = d.body.length;
        if (d.cursor >= 0) {
            const lines = d.body.split('\n');
            pos = lines.slice(0, d.cursor).reduce((n, l) => n + l.length + 1, 0);
        }
        body.setSelectionRange(pos, pos);
        // Put the cursor's line in view.
        const lineH = parseFloat(getComputedStyle(body).lineHeight) || 19;
        body.scrollTop = Math.max(0, (d.cursor >= 0 ? d.cursor : 0) * lineH - 60);
    }
    updateStatus();
}

function closeCompose(force) {
    if (!state.composing) return;
    if (!force && state.dirty && !confirm('Throw away this message?')) return;
    state.composing = null;
    state.dirty = false;
    $('#compose').hidden = true;
    if (state.msg) {
        $('#view').hidden = false;
        $('#v-body').focus();
    } else showEmptyView();
    updateStatus();
}

$('#compose').addEventListener('input', () => { state.dirty = true; });
$('#c-cancel').addEventListener('click', () => closeCompose());
$('#c-area').addEventListener('change', () => {
    setComposeArea(areaById(Number($('#c-area').value)));
    composeCharsets($('#c-cs').value);
});

// composeCharsets fills the editor's charset picker; its default is the
// area's charset.
function composeCharsets(value) {
    const a = areaById(Number($('#c-area').value));
    const cs = (a && a.write_charset) || state.me.charset || 'CP866';
    fillCharsets($('#c-cs'), `Area (${cs})`, value);
}
$('#c-cs').addEventListener('change', () => $('#c-cs').classList.toggle('on', !!$('#c-cs').value));
$('#c-faddr').addEventListener('change', () => { $('#c-oaddr').textContent = `(${$('#c-faddr').value})`; });
$('#btn-new').addEventListener('click', () => run(() => openCompose('new')));

$('#compose').addEventListener('submit', (e) => { e.preventDefault(); run(saveCompose); });

async function saveCompose() {
    const d = state.composing;
    if (!d) return;
    const areaId = Number($('#c-area').value);
    const area = areaById(areaId);
    const req = {
        area_id: areaId,
        from: $('#c-from').value,
        from_addr: $('#c-faddr').value,
        to: $('#c-to').value,
        to_addr: $('#c-taddr').value,
        subject: $('#c-subj').value,
        body: $('#c-body').value,
        origin: $('#c-origin').value,
        orig_id: d.orig_id || 0,
        private: $('#c-pvt').checked,
        crash: $('#c-crash').checked,
        hold: $('#c-hold').checked,
        kill_sent: $('#c-ks').checked,
        charset: $('#c-cs').value,
    };
    if (!req.subject.trim() && !confirm('Send without a subject?')) return;
    const res = d.edit_id
        ? await api(`/api/messages/${d.edit_id}`, { method: 'PUT', body: req })
        : await api('/api/messages', { method: 'POST', body: req });
    const what = d.edit_id ? 'Changed' : `Saved to ${area.tag}`;
    toast(state.me.scan ? `${what}; sending.` : `${what}; it goes out with the next scan.`);
    closeCompose(true);
    await loadAreas();
    if (res.area_id === state.areaId) {
        await openArea(state.areaId, { selectId: res.id, keepFilter: true });
        if (d.edit_id) await loadMessage(res.id); // show the new text
    }
}

// Nodelist: suggestions while typing a name, and who an address is.
let suggestTimer = 0;
$('#c-to').addEventListener('input', () => {
    if (!$('#compose').classList.contains('is-netmail') || !state.me.nodelist) return;
    clearTimeout(suggestTimer);
    const q = $('#c-to').value.trim();
    if (q.length < 3) { $('#c-suggest').hidden = true; return; }
    suggestTimer = setTimeout(() => run(async () => {
        const nodes = await api(`/api/nodes?q=${encodeURIComponent(q)}`);
        const box = $('#c-suggest');
        box.replaceChildren();
        for (const n of nodes) {
            const row = el('div');
            row.append(el('span', 'a', n.address), el('span', null, n.sysop), el('span', 'muted', `${n.name}, ${n.location}`));
            row.addEventListener('mousedown', (e) => {
                e.preventDefault();
                $('#c-to').value = n.sysop;
                $('#c-taddr').value = n.address;
                box.hidden = true;
                showNode(n);
                state.dirty = true;
            });
            box.append(row);
        }
        box.hidden = nodes.length === 0;
    }), 250);
});
$('#c-to').addEventListener('blur', () => setTimeout(() => { $('#c-suggest').hidden = true; }, 150));
$('#c-taddr').addEventListener('change', () => lookupNode($('#c-taddr').value));

function showNode(n) {
    $('#c-node').textContent = n ? `${n.name} · ${n.location} · ${n.sysop}${n.status ? ' · ' + n.status : ''}` : '';
}
async function lookupNode(addr) {
    if (!state.me.nodelist || !addr.trim()) { showNode(null); return; }
    try {
        const nodes = await api(`/api/nodes?q=${encodeURIComponent(addr.trim())}`);
        if (nodes.length) showNode(nodes[0]);
        else $('#c-node').textContent = 'Not in the nodelist.';
    } catch (e) { showNode(null); }
}

$('#c-body').addEventListener('keyup', updateCaret);
$('#c-body').addEventListener('click', updateCaret);
function updateCaret() {
    const b = $('#c-body');
    const before = b.value.slice(0, b.selectionStart);
    const line = before.split('\n').length;
    const col = before.length - before.lastIndexOf('\n');
    $('#c-pos').textContent = `Line ${line}, Col ${col}`;
}

// ---- Status bar --------------------------------------------------------------

function updateStatus() {
    const left = [];
    if (state.area) {
        left.push(state.area.tag);
        if (state.sel >= 0) left.push(`Msg ${state.view[state.sel] + 1}/${state.msgs.length}`);
        const a = areaById(state.areaId);
        if (a && a.unread) left.push(`${a.unread} unread`);
        if (state.filter) left.push(`filter: ${state.view.length} shown`);
        if (state.picked.size) left.push(`${state.picked.size} selected`);
    }
    if (state.composing) left.push('Writing — Ctrl+Enter saves, Esc cancels');
    $('#st-left').textContent = left.join('  ·  ');
    if (state.me) $('#st-right').textContent = `${state.me.name}, ${state.me.addresses[0] || ''}  ·  ? keys  ·  moread ${state.me.version}`;
}

// ---- Keys --------------------------------------------------------------------

function inField(t) {
    return t && (t.tagName === 'INPUT' || t.tagName === 'TEXTAREA' || t.tagName === 'SELECT' || t.isContentEditable);
}

document.addEventListener('keydown', (e) => {
    if ($('#app').hidden || document.querySelector('dialog[open]')) return;

    if (state.composing) {
        if ((e.ctrlKey || e.metaKey) && e.key === 'Enter') {
            e.preventDefault();
            $('#compose').requestSubmit();
        } else if (e.key === 'Escape') {
            if (!$('#c-suggest').hidden) { $('#c-suggest').hidden = true; return; }
            e.preventDefault();
            closeCompose();
        }
        return;
    }
    if (inField(e.target)) {
        if (e.target.id === 'filter' && e.key === 'Enter') {
            e.preventDefault();
            const q = e.target.value.trim();
            if (q) run(() => runSearch(q));
            else if (state.search) exitSearch();
            return;
        }
        if (e.key === 'Escape') {
            e.preventDefault();
            e.target.blur();
            $('#list').focus();
        }
        return;
    }
    if (e.ctrlKey || e.metaKey || e.altKey) return;

    // The area list has its own keys while it has the focus.
    if (document.activeElement === $('#areas')) {
        const order = areaOrder();
        if (e.key === 'ArrowDown' || e.key === 'j') { state.areaCursor = Math.min(order.length - 1, state.areaCursor + 1); renderAreas(); scrollAreaCursor(); e.preventDefault(); return; }
        if (e.key === 'ArrowUp' || e.key === 'k') { state.areaCursor = Math.max(0, state.areaCursor - 1); renderAreas(); scrollAreaCursor(); e.preventDefault(); return; }
        if (e.key === 'Enter' || e.key === 'ArrowRight') {
            const a = order[state.areaCursor];
            if (a) run(async () => { await openArea(a.id); $('#v-body').focus(); });
            e.preventDefault();
            return;
        }
    }

    // [ and ] by the key's place, so they work in any keyboard layout;
    // with Shift ({ and }) to the areas with unread mail.
    if (e.code === 'BracketLeft' || e.code === 'BracketRight' || '[]{}'.includes(e.key) && e.key.length === 1) {
        const dir = e.code === 'BracketRight' || e.key === ']' || e.key === '}' ? 1 : -1;
        if (e.shiftKey || e.key === '{' || e.key === '}') nextAreaWithUnread(dir);
        else nextArea(dir);
        e.preventDefault();
        return;
    }
    // Shift+arrows: select a run of messages.
    if (e.shiftKey && (e.key === 'ArrowRight' || e.key === 'ArrowLeft')) {
        const to = state.sel + (e.key === 'ArrowRight' ? 1 : -1);
        if (state.sel >= 0 && to >= 0 && to < state.view.length) {
            if (state.anchor < 0) state.anchor = state.sel;
            pickRange(state.sel, to);
            select(to);
        }
        e.preventDefault();
        return;
    }

    const body = $('#v-body');
    const page = body.clientHeight * 0.9;
    const k = e.key;
    let handled = true;
    switch (k) {
        case 'ArrowRight': case 'j': select(state.sel + 1); break;
        case 'ArrowLeft': case 'k': select(state.sel - 1); break;
        case 'ArrowDown': body.scrollBy(0, 40); break;
        case 'ArrowUp': body.scrollBy(0, -40); break;
        case 'PageDown': body.scrollBy(0, page); break;
        case 'PageUp': body.scrollBy(0, -page); break;
        // < and > as well: a MacBook keyboard has no Home and End keys.
        case 'Home': case '<': select(0); break;
        case 'End': case '>': select(state.view.length - 1); break;
        case ' ':
            if (!$('#view').hidden && body.scrollTop + body.clientHeight < body.scrollHeight - 4) body.scrollBy(0, page);
            else nextUnread();
            break;
        case 'a': case 'A': $('#areas').focus(); renderAreas(); scrollAreaCursor(); break;
        case 'r': run(() => openCompose('reply')); break;
        case 'R': run(moveReply); break;
        case 'n': case 'N': run(() => openCompose('reply', { netmail: true })); break;
        case 'f': case 'F': run(() => openCompose('forward')); break;
        case 'e': case 'Insert': run(() => openCompose('new')); break;
        case 'E': run(() => openCompose('edit')); break;
        case 'm': run(toggleMark); break;
        case 'u': case 'U': run(markUnread); break;
        case 'C': run(catchUp); break;
        case 'c': if (state.msg && state.msg.replies.length) gotoMessage(state.msg.replies[0]); break;
        case 'p': case 'P': if (state.msg && state.msg.reply_to) gotoMessage(state.msg.reply_to); break;
        case 'v': case 'V': toggleKludges(); break;
        case 'Escape':
            if (state.picked.size) clearPicked();
            else if (state.search) exitSearch();
            else handled = false;
            break;
        case '*': pickAll(); break;
        case 'S': run(poke); break;
        case 'M': run(openMailer); break;
        case 't': case 'T': setThreads(!state.threaded); toast(state.threaded ? 'Threads' : 'Flat list'); break;
        case 'x': case 'X':
            if (threadsOn() && state.sel >= 0) toggleThread(state.tree[state.sel].rootId);
            break;
        case 'l': case 'L': {
            const order = ['auto', 'rows', 'columns'];
            const next = order[(order.indexOf(layoutPref()) + 1) % order.length];
            setLayout(next);
            toast(`Layout: ${next === 'auto' ? `auto (${effectiveLayout()} now)` : next}`);
            break;
        }
        // Backspace too: a MacBook's Delete key sends it.
        case 'Delete': case 'Backspace': run(deleteMessages); break;
        case '/': $('#filter').focus(); break;
        case '?': $('#help').showModal(); break;
        default: handled = false;
    }
    if (handled) e.preventDefault();
});

function scrollAreaCursor() {
    const order = areaOrder();
    const a = order[state.areaCursor];
    if (!a) return;
    const row = $(`#areas .area[data-id="${a.id}"]`);
    if (row) row.scrollIntoView({ block: 'nearest' });
}
$('#areas').addEventListener('blur', () => renderAreas());

$('#filter').addEventListener('input', () => {
    if (state.search) return; // in search results, Enter searches again
    state.filter = $('#filter').value;
    const keepId = state.msg && state.msg.id;
    applyFilter();
    state.sel = state.view.findIndex((i) => state.msgs[i].id === keepId);
    $('#list').scrollTop = 0;
    if (state.sel >= 0) ensureVisible(state.sel);
    renderList();
    updateStatus();
});

$('#btn-help').addEventListener('click', () => $('#help').showModal());
$('#toggle-sidebar').addEventListener('click', () => $('#sidebar').classList.toggle('open'));

// ---- Layout -----------------------------------------------------------------------

// The chosen layout: auto (columns on a wide window), rows or columns.
function layoutPref() {
    const v = localStorage.getItem('moread-layout');
    return v === 'rows' || v === 'columns' ? v : 'auto';
}

function effectiveLayout() {
    const w = window.innerWidth;
    if (w <= 820) return 'rows'; // phones: the narrow layout
    const p = layoutPref();
    if (p === 'auto') return w >= 1280 ? 'columns' : 'rows';
    return p;
}

function applyLayout() {
    const app = $('#app');
    const l = effectiveLayout();
    if (app.dataset.layout === l) return;
    app.dataset.layout = l;
    ROW_H = l === 'columns' ? 48 : 28;
    $('#list-spacer').style.height = `${state.view.length * ROW_H}px`;
    if (state.sel >= 0) ensureVisible(state.sel);
    renderList();
}

function setLayout(v) {
    if (v === 'auto') localStorage.removeItem('moread-layout');
    else localStorage.setItem('moread-layout', v);
    $('#layout').value = v;
    applyLayout();
}

$('#layout').value = layoutPref();
$('#layout').addEventListener('change', () => { setLayout($('#layout').value); $('#layout').blur(); });
window.addEventListener('resize', applyLayout);
applyLayout();

// ---- Theme and splitter ----------------------------------------------------------

(function theme() {
    const sel = $('#theme');
    sel.value = localStorage.getItem('moread-theme') || 'auto';
    sel.addEventListener('change', () => {
        const t = sel.value;
        if (t === 'auto') {
            localStorage.removeItem('moread-theme');
            document.documentElement.removeAttribute('data-theme');
        } else {
            localStorage.setItem('moread-theme', t);
            document.documentElement.setAttribute('data-theme', t);
        }
        sel.blur();
    });
})();

// The divider between list and message: its height in rows, its width in
// columns, each remembered on its own.
(function splitter() {
    const main = document.querySelector('.main');
    for (const v of ['--list-h', '--list-w']) {
        const saved = localStorage.getItem('moread' + v.slice(1));
        if (saved) main.style.setProperty(v, saved);
    }
    $('#splitter').addEventListener('pointerdown', (e) => {
        e.preventDefault();
        const rect = main.getBoundingClientRect();
        const cols = $('#app').dataset.layout === 'columns';
        const prop = cols ? '--list-w' : '--list-h';
        const move = (ev) => {
            if (cols) {
                const px = Math.min(rect.width * 0.6, Math.max(260, ev.clientX - rect.left));
                main.style.setProperty(prop, `${Math.round(px)}px`);
            } else {
                const pct = Math.min(80, Math.max(12, ((ev.clientY - rect.top) / rect.height) * 100));
                main.style.setProperty(prop, `${pct.toFixed(1)}%`);
            }
            renderList();
        };
        const up = () => {
            window.removeEventListener('pointermove', move);
            window.removeEventListener('pointerup', up);
            localStorage.setItem('moread' + prop.slice(1), main.style.getPropertyValue(prop));
        };
        window.addEventListener('pointermove', move);
        window.addEventListener('pointerup', up);
    });
})();

// ---- Start and refresh -------------------------------------------------------------

async function refresh() {
    if (state.composing || $('#app').hidden) return;
    const before = areaById(state.areaId);
    const beforeCount = before ? before.count : 0;
    await loadAreas();
    const after = areaById(state.areaId);
    if (after && after.count !== beforeCount) {
        await openArea(state.areaId, { keep: true, keepFilter: true });
    }
    updateStatus();
}

async function start() {
    try {
        state.me = await api('/api/me');
    } catch (e) {
        if (e.status !== 401) toast(e.message, true);
        return;
    }
    $('#app').hidden = false;
    $('#foot-tear').textContent = `--- moread ${state.me.version}`;
    $('#foot-origin').textContent = ` * Origin: ${state.me.origin || ''} (${state.me.addresses[0] || ''})`;
    await loadAreas();
    // Open the first area with unread mail, netmail first.
    const first = areaOrder().find((a) => a.unread > 0) || areaOrder()[0];
    if (first) await openArea(first.id);
    updateStatus();
    $('#list').focus();
    clearInterval(start.timer);
    start.timer = setInterval(() => run(refresh), 60000);
    $('#btn-poke').hidden = !state.me.poke;
    showTossButton(state.me.toss);
    $('#btn-password').hidden = state.me.password_in_config;
    if (state.me.mailer) run(loadMailerStatus);
    startEvents();
}

// ---- Tosser and new mail --------------------------------------------------------

async function poke() {
    if (!state.me.poke) { toast('No poke flag is set up (flags.poke in moread.yaml).'); return; }
    const r = await api('/api/poke', { method: 'POST' });
    const done = r.done || ['toss'];
    if (done.length === 1 && done[0] === 'toss') toast(r.via === 'mailer' ? 'Asked the mailer to toss.' : 'Asked the tosser to run.');
    else toast(`Asked the mailer: ${done.join(', ')}.`);
}

// ---- The toss button ---------------------------------------------------------------

function showTossButton(tb) {
    if (!tb) return;
    state.me.toss = tb;
    const b = $('#btn-poke');
    b.textContent = tb.label;
    b.title = `${tb.do.join(', ')} (Shift+S)`;
    $('#md-toss').textContent = tb.label;
    $('#md-toss').title = tb.do.join(', ');
}

// fillTossForm puts the button's settings in the Mailer dialog's form.
function fillTossForm(m) {
    const tb = state.me.toss;
    if (!tb) return;
    $('#tb-label').value = tb.label;
    $('#tb-do').value = tb.do.join('\n');
    $('#tb-error').textContent = '';
    const cfg = tb.config || {};
    $('#tb-from').textContent = tb.from === 'page'
        ? `Set on this page. The configuration's: ${cfg.label} (${(cfg.do || []).join(', ')}).`
        : tb.from === 'config' ? 'From the configuration (toss_button).' : '';
    $('#tb-reset').hidden = tb.from !== 'page';
    const known = [];
    const jobs = ((m && m.jobs) || []).map((j) => j.name).filter((n) => n !== 'toss');
    if (jobs.length) known.push(`Jobs: ${jobs.join(', ')}`);
    const links = ((m && m.links) || []).map((l) => l.address);
    if (links.length) known.push(`Links: ${links.join(', ')}`);
    $('#tb-known').textContent = known.join(' · ');
    $('#tb-form').querySelectorAll('input, textarea, button').forEach((x) => { x.disabled = !tb.can_save; });
    if (!tb.can_save) $('#tb-error').textContent = 'moread has no data folder (data_dir) to keep it in; set toss_button in the configuration.';
}

$('#tb-form').addEventListener('submit', (e) => {
    e.preventDefault();
    run(async () => {
        try {
            const tb = await api('/api/toss-button', { method: 'PUT', body: {
                label: $('#tb-label').value, do: $('#tb-do').value.split('\n'),
            } });
            showTossButton(tb);
            fillTossForm(fillTossForm.m);
            toast('Toss button saved');
        } catch (err) {
            if (err.status === 400) $('#tb-error').textContent = err.message;
            else throw err;
        }
    });
});
$('#tb-reset').addEventListener('click', () => run(async () => {
    showTossButton(await api('/api/toss-button', { method: 'DELETE' }));
    fillTossForm(fillTossForm.m);
    toast('The toss button is the configuration\'s again');
}));

// ---- The mailer (momail) ----------------------------------------------------------

const mailer = { up: null, text: '', calls: new Set(), runs: new Set(), timer: 0 };

function fmtTime(iso) {
    const d = new Date(iso);
    return isNaN(d) ? '' : `${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

// tossSummary puts a toss's result in a few words.
function tossSummary(run) {
    if (!run.ok) return `failed: ${run.error || 'see the mailer log'}`;
    const s = run.summary;
    if (!s) return 'done';
    const parts = [];
    if (s.stored) {
        const areas = Object.keys(s.areas || {});
        parts.push(`${s.stored} new${areas.length ? ' in ' + (areas.length > 2 ? `${areas.length} areas` : areas.join(', ')) : ''}`);
    }
    if (s.exported) parts.push(`${s.exported} sent`);
    if (s.problems && s.problems.length) parts.push(`${s.problems.length} problem${s.problems.length === 1 ? '' : 's'}`);
    return parts.length ? parts.join(', ') : 'nothing new';
}

function setMailerStatus(kind, text) {
    const b = $('#st-mailer');
    b.hidden = false;
    b.classList.remove('up', 'busy', 'down');
    if (kind) b.classList.add(kind);
    mailer.text = text;
    $('#st-mailer-text').textContent = text;
}

function onMailerEvent(ev) {
    const d = ev.data || {};
    switch (ev.type) {
        case 'connection':
            mailer.up = d.up;
            if (d.up) run(loadMailerStatus);
            else setMailerStatus('down', 'mailer offline');
            break;
        case 'toss_started':
            setMailerStatus('busy', 'Tossing…');
            break;
        case 'toss_finished':
            setMailerStatus('up', `Toss ${fmtTime(d.finished)}: ${tossSummary(d)}`);
            if (!d.ok) toast(`Toss failed: ${d.error || 'see the mailer log'}`, true);
            else if (d.summary && (d.summary.stored || d.summary.exported)) toast(`Tossed: ${tossSummary(d)}`);
            break;
        case 'job_finished':
            // The tosser's own events say it already; this is for the others.
            if (d.job && d.job !== 'toss' && mailer.runs.has(d.job)) {
                mailer.runs.delete(d.job);
                if (d.ok) toast(`${d.job}: done`);
                else toast(`${d.job} failed: ${d.error || 'exit ' + d.exit_code}`, true);
            }
            break;
        case 'session_started':
            setMailerStatus('busy', d.direction === 'OUT' ? `Calling ${d.remote}…` : `Session with ${d.remote}…`);
            break;
        case 'session_ended': {
            const ok = !d.error && d.state !== 'Error' && d.state !== 'Busy';
            const what = ok
                ? `${d.remote}: ${d.files_received || 0} received, ${d.files_sent || 0} sent`
                : `${d.remote}: ${d.error || d.state}`;
            setMailerStatus(ok ? 'up' : 'down', what);
            if (mailer.calls.has(d.remote)) {
                mailer.calls.delete(d.remote);
                toast(ok ? `Session with ${what}` : `Call to ${what}`, !ok);
            }
            break;
        }
    }
    if ($('#mailer-dialog').open) run(loadMailerDialog);
}

// loadMailerStatus sets the status bar from the mailer's state.
async function loadMailerStatus() {
    const m = await api('/api/mailer');
    if (!m.configured) return;
    if (!m.connected) { setMailerStatus('down', 'mailer offline'); return; }
    const t = m.tosser || {};
    if (t.running) setMailerStatus('busy', 'Tossing…');
    else if (m.sessions && m.sessions.length) setMailerStatus('busy', `Session with ${m.sessions[0].remote}…`);
    else if (t.last && t.last.finished) setMailerStatus(t.last.ok ? 'up' : 'down', `Toss ${fmtTime(t.last.finished)}: ${tossSummary(t.last)}`);
    else setMailerStatus('up', 'mailer');
}

function cells(row, ...items) {
    for (const it of items) {
        const td = typeof it === 'string' ? el('td', null, it) : it;
        row.append(td);
    }
    return row;
}

async function loadMailerDialog() {
    const m = await api('/api/mailer');
    $('#md-error').textContent = m.connected ? '' : (m.error || 'The mailer cannot be reached.');
    $('#md-node').textContent = m.connected ? `${m.address} · momail ${m.version}${m.muted ? ' · muted' : ''}` : '';
    $('#md-toss').disabled = !m.connected;

    const t = m.tosser || {};
    const tb = $('#md-tosser');
    tb.replaceChildren();
    if (!t.configured) tb.append(el('p', 'muted', 'No tosser is set up in the mailer (tosser in its config).'));
    else {
        const p = el('p');
        if (t.running) p.textContent = `Running since ${fmtTime(t.running.started)} (${t.running.reason})${t.pending ? '; another run is asked for' : ''}.`;
        else if (t.last) p.textContent = `Last run ${fmtTime(t.last.finished)} (${t.last.reason}): ${tossSummary(t.last)}.`;
        else p.textContent = 'Not run yet.';
        tb.append(p);
        const s = t.last && t.last.summary;
        if (!t.running && s && ((s.areas && Object.keys(s.areas).length) || (s.problems && s.problems.length))) {
            const table = el('table');
            for (const [area, n] of Object.entries(s.areas || {})) table.append(cells(el('tr'), el('td', 'addr', area), `${n} new`));
            for (const pr of s.problems || []) table.append(cells(el('tr'), el('td', 'addr', '!'), pr));
            tb.append(table);
        }
    }

    // Jobs other than the tosser, with a Run button each.
    const jobs = (m.jobs || []).filter((j) => j.name !== 'toss');
    $('#md-jobs-section').hidden = jobs.length === 0;
    const jb = $('#md-jobs');
    jb.replaceChildren();
    if (jobs.length) {
        const table = el('table');
        for (const j of jobs) {
            const state = el('td');
            if (j.running) {
                state.textContent = `running since ${fmtTime(j.running.started)}${j.pending ? ', again after' : ''}`;
            } else if (j.last) {
                const when = `${fmtTime(j.last.finished)} (${j.last.reason})`;
                if (j.last.ok) state.textContent = `done ${when}`;
                else {
                    state.append(el('span', 'err', `failed ${when}`));
                    if (j.last.error) state.title = j.last.error;
                }
                if (j.last.output) state.title = (state.title ? state.title + '\n\n' : '') + j.last.output;
            } else {
                state.textContent = 'not run yet';
            }
            const cmd = el('td', 'cmd', j.command);
            cmd.title = j.command + (j.after_session ? '\n(also after every session that brings files)' : '');
            const act = el('td', 'act');
            const b = el('button', 'btn', j.running ? 'Again' : 'Run');
            b.type = 'button';
            b.disabled = !m.connected;
            b.title = j.running ? 'Run it once more when this run ends' : `Run ${j.name} now`;
            b.addEventListener('click', () => run(async () => {
                await api('/api/mailer/run', { method: 'POST', body: { job: j.name } });
                mailer.runs.add(j.name);
                toast(`Asked the mailer to run ${j.name}.`);
                loadMailerDialog();
            }));
            act.append(b);
            table.append(cells(el('tr'), el('td', 'addr', j.name), cmd, state, act));
        }
        jb.append(table);
    }

    const sb = $('#md-sessions');
    sb.replaceChildren();
    if (!m.sessions || !m.sessions.length) sb.append(el('p', 'muted', 'None now.'));
    else {
        const table = el('table');
        for (const x of m.sessions) {
            const info = el('td');
            info.append(document.createTextNode(`${x.direction === 'OUT' ? 'calling' : 'called by'} · ${x.state}${x.current_file ? ' · ' + x.current_file : ''}`));
            if (x.file_size) {
                const bar = el('div', 'bar');
                const fill = el('span');
                fill.style.width = `${Math.min(100, Math.round((x.file_pos / x.file_size) * 100))}%`;
                bar.append(fill);
                info.append(bar);
            }
            table.append(cells(el('tr'), el('td', 'addr', x.remote), info, `${x.files_received} in, ${x.files_sent} out`));
        }
        sb.append(table);
    }

    const qb = $('#md-queue');
    qb.replaceChildren();
    if (!m.queue || !m.queue.length) qb.append(el('p', 'muted', 'Nothing.'));
    else {
        const table = el('table');
        for (const q of m.queue) {
            const kb = Math.ceil(((q.netmail_size || 0) + (q.echomail_size || 0)) / 1024);
            table.append(cells(el('tr'), el('td', 'addr', q.address), `${q.flavor}${q.is_suspended ? ', suspended' : ''}`, `${q.files} file${q.files === 1 ? '' : 's'}, ${kb} KB`));
        }
        qb.append(table);
    }

    const lb = $('#md-links');
    lb.replaceChildren();
    if (!m.links || !m.links.length) lb.append(el('p', 'muted', 'No links in the mailer\'s config.'));
    else {
        const table = el('table');
        for (const l of m.links) {
            const st = l.stats || {};
            let res = 'no sessions yet';
            if (l.active) res = 'in a session now';
            else if (st.failed_in_a_row && st.last_failure) res = `failing since ${new Date(st.last_failure).toLocaleString()}${st.last_error ? ': ' + st.last_error : ''}`;
            else if (st.last_success) res = `last session ${new Date(st.last_success).toLocaleString()}`;
            const act = el('td', 'act');
            const b = el('button', 'btn', 'Call');
            b.type = 'button';
            b.disabled = !m.connected || l.active;
            b.addEventListener('click', () => run(async () => {
                await api('/api/mailer/call', { method: 'POST', body: { address: l.address } });
                mailer.calls.add(l.address);
                toast(`Calling ${l.address}…`);
                loadMailerDialog();
            }));
            act.append(b);
            table.append(cells(el('tr'), el('td', 'addr', l.address), res, act));
        }
        lb.append(table);
    }    return m;
}

async function openMailer() {
    if (!state.me.mailer) { toast('moread works without a mailer (mailer in moread.yaml).'); return; }
    fillTossForm.m = await loadMailerDialog();
    fillTossForm(fillTossForm.m);
    $('#mailer-dialog').showModal();
    // Transfers move on: look again while the dialog is open.
    clearInterval(mailer.timer);
    mailer.timer = setInterval(() => {
        if (!$('#mailer-dialog').open) { clearInterval(mailer.timer); return; }
        loadMailerDialog().catch(() => {});
    }, 2000);
}

$('#st-mailer').addEventListener('click', () => run(openMailer));
$('#md-close').addEventListener('click', () => $('#mailer-dialog').close());
$('#md-toss').addEventListener('click', () => run(async () => { await poke(); loadMailerDialog(); }));
$('#btn-poke').addEventListener('click', () => { run(poke); $('#btn-poke').blur(); });

const totalUnread = () => state.areas.reduce((n, a) => n + a.unread, 0);

// When the server says mail was tossed: refresh now and say how much came.
async function onNewMail() {
    const before = totalUnread();
    if (state.composing) await loadAreas(); // do not disturb the editor
    else await refresh();
    const n = totalUnread() - before;
    if (n > 0) toast(`${n} new message${n === 1 ? '' : 's'}`);
}

function startEvents() {
    stopEvents();
    if (typeof EventSource === 'undefined') return;
    const es = new EventSource('/api/events');
    es.addEventListener('mail', () => run(onNewMail));
    es.addEventListener('mailer', (e) => { try { onMailerEvent(JSON.parse(e.data)); } catch (err) { /* ignore */ } });
    es.onerror = () => {
        // Logged out (or the server is gone): the browser would retry for
        // ever. The page's own refresh notices a lost login.
        if ($('#app').hidden) stopEvents();
    };
    startEvents.es = es;
}

function stopEvents() {
    if (startEvents.es) startEvents.es.close();
    startEvents.es = null;
}

start();
