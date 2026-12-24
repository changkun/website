// Copyright 2026 Changkun Ou. All rights reserved.
// Use of this source code is governed by a MIT
// license that can be found in the LICENSE file.

// The button under each book that saves it on the device, to read without a
// connection. What a copy holds is the server's to say (internal/offline);
// this fetches its files, keeps them in a cache of the browser, and
// registers /offline-sw.js for the book's folder, which answers from the
// copy when the network does not. This page and the homepage are saved with
// the first book, so that a reader without a connection finds the way to it.
//
// A copy is of one edition. Its cache carries the digest of its content in
// the name, and a record says which cache is the book's: the record is
// written when every file is in, so a reader has the old copy or the new
// one and never a mix. A copy that is out of date is brought up to date
// when this page opens.

const PREFIX = '/books/offline/';
const RECORDS = 'offline-books'; // as in /offline-sw.js
const WORKER = '/offline-sw.js';
const WAY = ['books', 'home']; // the copies of this page and of the homepage
const AT_ONCE = 16;

const root = document.documentElement;
const lang = () => (root.getAttribute('data-lang') === 'zh' ? 'zh' : 'en');

const WORDS = {
    en: {
        save: 'Save offline', saveLabel: (t) => `Save ${t} to read offline`,
        saving: (p) => `Saving ${p}%`, stop: 'Stop', stopLabel: (t) => `Stop saving ${t}`,
        updating: (p) => `Updating ${p}%`,
        saved: 'Saved', remove: 'Remove', removeLabel: (t) => `Remove the saved copy of ${t}`,
        resume: (p) => `Continue at ${p}%`, dropLabel: (t) => `Delete what is saved of ${t}`, full: 'No space left', failed: 'Not saved. Retry',
        absent: 'Not saved', mb: (n) => `${n} MB`,
    },
    zh: {
        save: '离线保存', saveLabel: (t) => `保存《${t}》，离线阅读`,
        saving: (p) => `正在保存 ${p}%`, stop: '停止', stopLabel: (t) => `停止保存《${t}》`,
        updating: (p) => `正在更新 ${p}%`,
        saved: '已保存', remove: '删除', removeLabel: (t) => `删除已保存的《${t}》`,
        resume: (p) => `继续保存 ${p}%`, dropLabel: (t) => `删除《${t}》已下载的部分`, full: '空间不足', failed: '保存失败，重试',
        absent: '未保存', mb: (n) => `${n} MB`,
    },
};

const ICONS = {
    save: '<path d="M8 2.5v7.5M4.8 7 8 10.2 11.2 7M3 13.5h10"/>',
    drop: '<path d="M4.5 4.5l7 7M11.5 4.5l-7 7"/>',
    saved: '<path d="M3.2 8.4 6.6 11.8 12.8 4.8"/>',
};
const icon = (name) => `<svg viewBox="0 0 16 16" aria-hidden="true"><g fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round">${ICONS[name]}</g></svg>`;

// ---- Copies kept in the browser ----------------------------------------------

const recordKey = (id) => `${PREFIX}${id}.json`;
const cacheName = (id, digest) => `offline-books ${id} ${digest}`;

async function readRecords() {
    if (!await caches.has(RECORDS)) return new Map(); // opening it would make it
    const cache = await caches.open(RECORDS);
    const all = await Promise.all((await cache.keys()).map(async (key) => (await cache.match(key))?.json()));
    return new Map(all.filter(Boolean).map((r) => [r.id, r]));
}

const json = (v) => new Response(JSON.stringify(v), { headers: { 'Content-Type': 'application/json' } });

async function hashOf(bytes) {
    const d = new Uint8Array(await crypto.subtle.digest('SHA-256', bytes));
    return Array.from(d.subarray(0, 16), (b) => b.toString(16).padStart(2, '0')).join('');
}

const pause = (ms) => new Promise((done) => setTimeout(done, ms));

class Changed extends Error {} // the book was published again meanwhile

// fetchFile returns a file as the manifest has it. A connection that drops,
// or that has not brought the file in STALL ms, is tried again twice.
const STALL = 90000;
async function fetchFile(f, signal) {
    for (let attempt = 0; ; attempt++) {
        try {
            const path = f.path.split('/').map(encodeURIComponent).join('/');
            const r = await fetch(`${PREFIX}file/${f.hash}${path}`, {
                cache: 'no-store', // the browser's own cache would hold it a second time
                signal: AbortSignal.any ? AbortSignal.any([signal, AbortSignal.timeout(STALL)]) : signal,
            });
            if (r.status === 404) throw new Changed(f.path);
            if (!r.ok) throw new Error(`${f.path}: ${r.status}`);
            const bytes = await r.arrayBuffer();
            if (await hashOf(bytes) !== f.hash) throw new Error(`${f.path}: not the content asked for`);
            // A response of its own: the fetched one has the address it was
            // fetched from, and a page or script resolves links against it.
            return new Response(bytes, {
                headers: {
                    'Content-Type': r.headers.get('Content-Type') ?? 'application/octet-stream',
                    'Content-Length': String(bytes.byteLength),
                },
            });
        } catch (error) {
            if (error instanceof Changed || signal.aborted || attempt === 2) throw error;
            await pause(500 * 3 ** attempt);
        }
    }
}

// download brings the copy id up to the server's state, telling progress
// from 0 to 1. Files that a copy on the device has already are taken from
// there: the last copy's, and those of an attempt that was cut short.
async function download(id, about, signal, progress) {
    for (let attempt = 0; ; attempt++) {
        const r = await fetch(recordKey(id), { cache: 'no-store', signal });
        if (!r.ok) throw new Error(`${id}: ${r.status}`);
        const m = await r.json();
        try {
            await fill(m, signal, progress);
        } catch (error) {
            if (error instanceof Changed && attempt < 2) {
                await pause(5500); // until the server has looked again
                continue;
            }
            throw error;
        }
        await enlist(m.scope);
        const { files, ...record } = m;
        Object.assign(record, about, { cache: cacheName(id, m.digest) });
        await (await caches.open(RECORDS)).put(recordKey(id), json(record));
        await clear(id, m.digest);
        return record;
    }
}

async function fill(m, signal, progress) {
    const cache = await caches.open(cacheName(m.id, m.digest));
    const have = new Set((await cache.keys()).map((k) => decodeURIComponent(new URL(k.url).pathname)));
    const old = (await readRecords()).get(m.id);
    const last = old && old.digest !== m.digest ? await caches.open(old.cache) : undefined;
    const before = new Map(((await (await last?.match(recordKey(m.id)))?.json())?.files ?? []).map((f) => [f.path, f.hash]));

    let done = 0;
    const step = (f) => { done += f.size; progress(m.size ? done / m.size : 1); };
    const left = [];
    for (const f of m.files) (have.has(f.path) ? step(f) : left.push(f));
    if (left.length === m.files.length) progress(0);

    let failure;
    async function work() {
        for (let f; !failure && (f = left.shift());) {
            try {
                signal.throwIfAborted();
                const kept = before.get(f.path) === f.hash ? await last.match(encodeURI(f.path)) : undefined;
                await cache.put(encodeURI(f.path), kept ?? await fetchFile(f, signal));
                step(f);
            } catch (error) {
                failure ??= error;
            }
        }
    }
    await Promise.all(Array.from({ length: AT_ONCE }, work));
    if (failure) throw failure;
    // The manifest goes in last, for the next update to compare with.
    await cache.put(recordKey(m.id), json({ files: m.files.map(({ path, hash }) => ({ path, hash })) }));
}

// clear deletes the caches of a copy, except the one with digest.
async function clear(id, digest) {
    const keep = digest && cacheName(id, digest);
    for (const name of await caches.keys()) {
        if (name.startsWith(cacheName(id, '')) && name !== keep) await caches.delete(name);
    }
}

// enlist has the worker answer for scope, and waits until it does.
async function enlist(scope) {
    const reg = await navigator.serviceWorker.register(WORKER, { scope });
    const worker = reg.active ?? reg.waiting ?? reg.installing;
    if (!worker || worker.state === 'activated') return;
    await new Promise((done, fail) => {
        const look = () => {
            if (worker.state === 'activated') done();
            if (worker.state === 'redundant') fail(new Error('the worker was not installed'));
        };
        worker.addEventListener('statechange', look);
        look();
    });
}

// discharge takes the worker off a book that no copy is left of.
async function discharge(scope) {
    for (const r of (await readRecords()).values()) if (r.scope === scope) return;
    const reg = await navigator.serviceWorker.getRegistration(scope);
    if (reg && new URL(reg.scope).pathname === scope) await reg.unregister();
}

async function forget(id, scope) {
    if (await caches.has(RECORDS)) {
        const list = await caches.open(RECORDS);
        await list.delete(recordKey(id));
        if ((await list.keys()).length === 0) await caches.delete(RECORDS);
    }
    await clear(id);
    if (scope) await discharge(scope);
}

// ---- The buttons -------------------------------------------------------------

// What the page knows of each copy: what the server has of it, the record
// of the one on the device, and what is going on with it.
const copies = new Map(); // by where the edition opens
let records = new Map();
let reached = false; // the server answered
const works = new Map(); // by ID: { share, update, stop }
const troubles = new Map(); // by ID: 'failed', 'full', or the share reached

const slots = Array.from(document.querySelectorAll('.book-offline'), (slot) => ({ slot, a: slot.parentElement.querySelector('.book') }));

const titleOf = (a) => a.querySelector('.book-title').textContent;
const percent = (share) => Math.min(99, Math.floor(share * 100));

function paint() {
    const t = WORDS[lang()];
    for (const { a, slot } of slots) {
        const start = a.getAttribute('href');
        const record = Array.from(records.values()).find((r) => r.start === start);
        const copy = copies.get(start);
        const id = copy?.id ?? record?.id;
        const work = works.get(id), trouble = troubles.get(id), title = titleOf(a);
        let html = '', state = '';
        if (work) {
            state = work.update ? t.updating(percent(work.share)) : t.saving(percent(work.share));
            html = '<span class="book-state"></span>'
                + (work.update ? '' : `<button type="button" data-do="stop" aria-label="${t.stopLabel(title)}">${t.stop}</button>`);
        } else if (record) {
            html = `<span class="book-state is-saved">${icon('saved')}${t.saved}</span>`
                + `<button type="button" data-do="remove" aria-label="${t.removeLabel(title)}">${t.remove}</button>`;
        } else if (copy) {
            const words = trouble === 'full' ? t.full : trouble === 'failed' ? t.failed : trouble !== undefined ? t.resume(percent(trouble)) : t.save;
            const size = trouble === undefined || trouble === 'full' ? `<span class="book-size">${t.mb(Math.max(1, Math.round(copy.download / 1e6)))}</span>` : '';
            html = `<button type="button" data-do="save" aria-label="${t.saveLabel(title)}">${icon('save')}${words}${size}</button>`
                + (typeof trouble === 'number' ? `<button type="button" data-do="drop" aria-label="${t.dropLabel(title)}">${icon('drop')}</button>` : '');
        } else if (!reached && !navigator.onLine) {
            html = `<span class="book-state">${t.absent}</span>`;
        }
        if (slot.dataset.html !== html) {
            // A reader on the keyboard stays where they were.
            const focused = slot.contains(document.activeElement);
            slot.dataset.html = html;
            slot.innerHTML = html;
            if (focused) slot.querySelector('button')?.focus();
        }
        // The share changes many times a second. Only its text is set, so
        // the button beside it stays the one that is being pressed.
        if (state) slot.querySelector('.book-state').textContent = state;
        slot.dataset.id = id ?? '';
    }
    note();
}

let painting = 0;
function paintSoon() {
    painting ||= requestAnimationFrame(() => { painting = 0; paint(); });
}

// Safari deletes what a site has stored after seven days of use without a
// visit to the site, unless it was opened from the home screen or the Dock.
// A reader who saves a book there is told so, until they say they know.
const TOLD = 'offline-told';
const tip = document.querySelector('.offline-note');
function note() {
    const safari = /^((?!chrome|android|crios|fxios|edgios).)*safari/i.test(navigator.userAgent);
    const installed = matchMedia('(display-mode: standalone)').matches || navigator.standalone === true;
    let told = false;
    try { told = localStorage.getItem(TOLD) === 'yes'; } catch { /* asked not to store */ }
    tip.hidden = !safari || installed || told || Array.from(records.keys()).every((id) => WAY.includes(id));
    const place = navigator.maxTouchPoints > 0;
    tip.querySelector('p').textContent = lang() === 'zh'
        ? `如果一周没有打开这个网站，Safari 可能会删除已保存的书。想长期保留，请把这一页添加到${place ? '主屏幕' : '程序坞'}，再从那里打开并保存。`
        : `Safari may delete saved books after a week without a visit to this site. To keep them, add this page to the ${place ? 'home screen' : 'Dock'}, open it from there, and save the books in it.`;
}
tip.querySelector('button').addEventListener('click', () => {
    try { localStorage.setItem(TOLD, 'yes'); } catch { /* asked not to store */ }
    tip.hidden = true;
});

async function save(copy, about, update = false) {
    if (works.has(copy.id)) return;
    const stop = new AbortController();
    const work = { share: 0, update, stop };
    let ended;
    work.end = new Promise((done) => { ended = done; });
    works.set(copy.id, work);
    troubles.delete(copy.id);
    paint();
    try {
        const record = await download(copy.id, about, stop.signal, (share) => { work.share = share; paintSoon(); });
        records.set(copy.id, record);
        if (!WAY.includes(copy.id)) navigator.storage?.persist?.().catch(() => {});
    } catch (error) {
        if (!stop.signal.aborted) console.error('offline:', error);
        if (stop.signal.aborted || update) return;
        troubles.set(copy.id, error.name === 'QuotaExceededError' ? 'full' : work.share > 0.01 ? work.share : 'failed');
    } finally {
        works.delete(copy.id);
        ended();
        paint();
    }
}

// cutShort finds what is left of saving a book when the page was closed on
// it, to go on from there, and deletes what no longer leads anywhere.
async function cutShort() {
    const byID = new Map(Array.from(copies.values(), (c) => [c.id, c]));
    for (const name of await caches.keys()) {
        const [kind, id, digest] = name.split(' ');
        if (kind !== RECORDS || !id || records.get(id)?.cache === name) continue;
        const copy = byID.get(id);
        if (copy?.digest !== digest) await caches.delete(name);
        else if (!records.has(id) && !WAY.includes(id)) troubles.set(id, (await (await caches.open(name)).keys()).length / copy.count);
    }
}

// The way to the books is saved with the first of them and goes with the last.
async function keepWay() {
    const none = Array.from(records.keys()).every((id) => WAY.includes(id));
    for (const id of WAY) {
        const record = records.get(id);
        const copy = Array.from(copies.values()).find((c) => c.id === id);
        if (none && record) {
            records.delete(id);
            await forget(id, record.scope);
        } else if (!none && copy && record?.digest !== copy.digest) {
            await save(copy, {}, true);
        }
    }
}

document.querySelector('.shelves').addEventListener('click', async (e) => {
    const button = e.target.closest('.book-offline button');
    if (!button) return;
    const slot = button.closest('.book-offline'), id = slot.dataset.id;
    const { a } = slots.find((s) => s.slot === slot);
    const copy = copies.get(a.getAttribute('href'));
    switch (button.dataset.do) {
    case 'save':
        // Saving an edition chooses it, as opening it from here does. The
        // book would otherwise send a reader on to the browser's language.
        if (a.dataset.langKey) try { localStorage.setItem(a.dataset.langKey, lang()); } catch { /* asked not to store */ }
        await save(copy, { title: titleOf(a), lang: lang() });
        break;
    case 'stop':
        works.get(id)?.stop.abort();
        await works.get(id)?.end;
        await forget(id);
        return;
    case 'drop':
        troubles.delete(id);
        await forget(id);
        break;
    case 'remove': {
        const { scope } = records.get(id);
        records.delete(id);
        paint();
        await forget(id, scope);
    }
    }
    await keepWay();
    paint();
});

async function start() {
    records = await readRecords();
    paint();
    try {
        const r = await fetch(`${PREFIX}index.json`, { cache: 'no-store' });
        if (!r.ok) throw new Error(`index: ${r.status}`);
        for (const c of (await r.json()).copies) copies.set(c.start, c);
        reached = true;
    } catch (error) {
        console.info('offline:', error);
    }
    if (!reached) return;
    // The browser looks for a new worker of a book when the book is opened,
    // and a reader may next do that without a connection.
    for (const reg of await navigator.serviceWorker.getRegistrations()) reg.update().catch(() => {});
    await cutShort();
    paint();
    // One book at a time: an update is not what the reader is waiting for.
    for (const c of copies.values()) {
        const record = records.get(c.id);
        if (!WAY.includes(c.id) && record && record.digest !== c.digest) {
            await save(c, { title: record.title, lang: record.lang }, true);
        }
    }
    await keepWay();
}

new MutationObserver(paint).observe(root, { attributes: true, attributeFilter: ['data-lang'] });
if ('serviceWorker' in navigator && 'caches' in window && window.isSecureContext) start().catch((error) => console.error('offline:', error));
