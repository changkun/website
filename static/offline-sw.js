// Copyright 2026 Changkun Ou. All rights reserved.
// Use of this source code is governed by a MIT
// license that can be found in the LICENSE file.

// Answers a saved book when the network does not. The books page
// (books/offline.js) saves the copies and registers this worker for the
// folder of each saved book, and for itself; a reader who saves nothing has
// no worker.
//
// The network goes first: a reader who is connected reads the book as it is
// published. A page is answered from the copy when the network fails, when
// the server does, or when nothing has come back for PATIENCE ms. What such
// a page then loads comes from the same copy, so a page and its stylesheet
// are never of two versions.

const RECORDS = 'offline-books'; // the cache with one record per copy
const PATIENCE = 5000;

// The pages answered from a copy, by client: the copy's ID. It is lost when
// the browser stops the worker; a page from a copy then asks the network
// first again, and still gets its files when there is none.
const reading = new Map();

const scope = new URL(self.registration.scope).pathname;

self.addEventListener('install', () => self.skipWaiting());
self.addEventListener('activate', (e) => e.waitUntil(self.clients.claim()));

self.addEventListener('fetch', (e) => {
    if (e.request.method !== 'GET') return;
    const url = new URL(e.request.url);
    if (url.origin !== self.location.origin) {
        // The stylesheet of the web font holds back a page until it comes
        // or fails, and on a dead connection that takes a minute.
        if (reading.has(e.clientId) && url.hostname === 'fonts.googleapis.com') {
            e.respondWith(new Response('', { headers: { 'Content-Type': 'text/css' } }));
        }
        return;
    }
    if (!url.pathname.startsWith(scope) || url.pathname.startsWith('/books/offline/')) return;
    e.respondWith(e.request.mode === 'navigate' ? page(e, url) : file(e, url));
});

async function page(e, url) {
    const answer = fetch(e.request).then((response) => ({ response }), (error) => ({ error }));
    const first = await Promise.race([answer, new Promise((done) => setTimeout(done, PATIENCE))]);
    if (first?.response && first.response.status < 500) return first.response;
    const found = await find(url);
    if (found) {
        if (e.resultingClientId) reading.set(e.resultingClientId, found.record.id);
        return found.response;
    }
    const { response } = first ?? await answer;
    return response ?? notSaved(url);
}

async function file(e, url) {
    const id = reading.get(e.clientId);
    if (id) {
        const found = await find(url, id);
        if (found) return ranged(e.request, found.response);
        return fetch(e.request);
    }
    try {
        return await fetch(e.request);
    } catch (error) {
        const client = e.clientId ? await self.clients.get(e.clientId) : undefined;
        const found = await find(url, undefined, client && new URL(client.url).pathname);
        if (found) return ranged(e.request, found.response);
        throw error;
    }
}

// records are the copies saved of this worker's book.
async function records() {
    if (!await caches.has(RECORDS)) return [];
    const cache = await caches.open(RECORDS);
    const all = await Promise.all((await cache.keys()).map(async (key) => (await cache.match(key))?.json()));
    return all.filter((r) => r && r.scope === scope);
}

// find looks for url in the copies: in the one named id first, then in the
// one whose book the page at from belongs to.
async function find(url, id, from = '') {
    const near = (r) => (r.id === id ? 2 : from.startsWith(r.start) ? 1 + r.start.length / 1000 : 0);
    const path = url.pathname.replace(/\/index\.html$/, '/');
    for (const record of (await records()).sort((a, b) => near(b) - near(a))) {
        const cache = await caches.open(record.cache);
        const response = await cache.match(path);
        if (response) return { record, response };
        // The server sends a folder without its slash on to the folder.
        if (!path.endsWith('/') && await cache.match(path + '/')) {
            return { record, response: Response.redirect(path + '/' + url.search) };
        }
    }
    return undefined;
}

// ranged answers a request for a part of a file, which is how a browser
// asks for sound and video, and Safari plays them from no other answer.
async function ranged(request, response) {
    const m = /^bytes=(\d*)-(\d*)$/.exec(request.headers.get('Range') ?? '');
    if (!m || (!m[1] && !m[2])) return response;
    const body = await response.blob();
    const start = m[1] ? Number(m[1]) : Math.max(0, body.size - Number(m[2]));
    const end = m[1] && m[2] ? Math.min(Number(m[2]), body.size - 1) : body.size - 1;
    if (start > end) {
        return new Response(null, { status: 416, headers: { 'Content-Range': `bytes */${body.size}` } });
    }
    const type = response.headers.get('Content-Type') ?? '';
    return new Response(body.slice(start, end + 1, type), {
        status: 206,
        headers: {
            'Accept-Ranges': 'bytes',
            'Content-Length': String(end - start + 1),
            'Content-Range': `bytes ${start}-${end}/${body.size}`,
            'Content-Type': type,
        },
    });
}

// notSaved is the page for an address that no copy has, such as the other
// language of a book saved in one.
async function notSaved(url) {
    const saved = (await records()).filter((r) => r.id !== 'books');
    const links = saved.map((r) => `<li><a href="${r.start}">${escape(r.title || r.start)}</a></li>`).join('');
    const zh = /\/zh(-cn)?\//.test(url.pathname) || (saved.length > 0 && saved.every((r) => r.lang === 'zh'));
    const t = zh
        ? { lang: 'zh-CN', title: '这一页没有保存在本机', text: '现在连不上网络，而这一页不在已保存的内容里。', open: '已保存的：', books: '全部著作', again: '重试' }
        : { lang: 'en', title: 'This page is not saved on this device', text: 'There is no connection, and this page is not part of what you saved.', open: 'Saved:', books: 'All books', again: 'Try again' };
    return new Response(`<!DOCTYPE html>
<html lang="${t.lang}"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>${t.title}</title>
<script>try{var t=localStorage.getItem('theme');if(t!=='light'&&t!=='dark')t=matchMedia('(prefers-color-scheme: dark)').matches?'dark':'light';document.documentElement.dataset.theme=t}catch(e){}</script>
<style>
:root{--bg:#fff;--text:#0d0d0d;--soft:#525252;--line:rgba(0,0,0,.14)}
[data-theme=dark]{--bg:#161616;--text:#ececec;--soft:#b4b4b4;--line:rgba(255,255,255,.14);color-scheme:dark}
body{margin:0;background:var(--bg);color:var(--soft);font:16px/1.65 -apple-system,BlinkMacSystemFont,'Segoe UI','PingFang SC','Noto Sans CJK SC','Microsoft YaHei',sans-serif}
main{max-width:560px;margin:0 auto;padding:96px 24px 24px}
h1{margin:0 0 10px;font-size:24px;line-height:1.3;color:var(--text);text-wrap:balance}
p{margin:0 0 16px}ul{margin:0 0 24px;padding-left:20px}a{color:var(--text);text-underline-offset:3px}
.ways{display:flex;gap:8px}.ways a{padding:6px 14px;border:1px solid var(--line);border-radius:8px;text-decoration:none;font-size:14px}
</style></head><body><main><h1>${t.title}</h1><p>${t.text}</p>${links && `<p>${t.open}</p><ul>${links}</ul>`}
<div class="ways"><a href="${escape(url.pathname + url.search)}">${t.again}</a><a href="/books/">${t.books}</a></div></main></body></html>`, {
        status: 503,
        headers: { 'Content-Type': 'text/html; charset=utf-8', 'Cache-Control': 'no-store' },
    });
}

function escape(s) {
    return s.replace(/[&<>"]/g, (c) => `&#${c.charCodeAt(0)};`);
}
