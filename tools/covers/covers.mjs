// covers.mjs renders the cover images of the books page, one WebP per book
// and language, into static/books/covers/ (English) and
// static/books/covers/zh/ (Chinese), and points the page at them.
//
// A book whose site shows a cover is photographed from that site, so the
// books page shows what a reader finds after the click. A book without one
// gets the cover drawn for it in drawn.html. After writing the images, the
// script sets each cover's <img> in static/books/index.html (src and height,
// and data-zh-src and data-zh-height for the Chinese) to the file's size and
// to a ?v= of its content, so a changed cover reaches browsers
// that hold the old one.
//
// Usage, from the repository root: make covers. Set CHROMIUM to a Chromium
// or chrome-headless-shell binary to use one already on disk; without it,
// run `npx playwright-core install chromium-headless-shell` here once.

import { createHash } from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { chromium } from 'playwright-core';

const here = path.dirname(fileURLToPath(import.meta.url));
const root = path.resolve(here, '../..');
const outDir = path.join(root, 'static/books/covers');
const page = path.join(root, 'static/books/index.html');
const drawn = 'file://' + path.join(here, 'drawn.html');
const drawnZh = drawn + '?lang=zh';

// The width of every image in pixels: three device pixels for each CSS
// pixel of a cover on a phone's two-book shelf (about 150px), and more
// than two for the widest cover elsewhere.
const W = 450;

// The English and the Chinese landing page of each book, and the element that
// is its cover, in the order of the books page. key is the localStorage entry
// in which a book that follows the browser's language keeps a choice.
// flat lays a cover drawn as a turning 3D book flat for the photograph.
const flat = `.cv-book, .cv-l { transform: none !important; }
  .cv-spine, .cv-pages, .cv-back, .cv-sheen, .cv-shadow { display: none !important; }`;
const books = [
  { name: 'scalable-oversight', url: 'https://changkun.de/scalable-oversight/en/', zh: 'https://changkun.de/scalable-oversight/zh/', sel: '.book-cover' },
  { name: 'alignbook', url: 'https://changkun.de/alignbook/en/', zh: 'https://changkun.de/alignbook/zh/', sel: '.book-cover' },
  { name: 'minterp', url: drawn, zh: drawnZh, sel: '#minterp' },
  { name: 'minllm', url: drawn, zh: drawnZh, sel: '#minllm' },
  { name: 'unverifiable-world', url: 'https://changkun.de/unverifiable-world/en/', zh: 'https://changkun.de/unverifiable-world/zh/', sel: '.book-cover' },
  { name: 'consensus-theories', url: 'https://changkun.de/consensus-theories/en/', zh: 'https://changkun.de/consensus-theories/zh/', sel: '.book-cover' },
  { name: 'public-relations', url: 'https://changkun.de/public-relations/en/', zh: 'https://changkun.de/public-relations/zh/', sel: '.book-cover' },
  { name: 'agent-eval', url: 'https://changkun.de/agent-eval/en/', zh: 'https://changkun.de/agent-eval/zh/', sel: '.book-cover' },
  { name: 'bobook', url: 'https://changkun.de/bobook/en/', zh: 'https://changkun.de/bobook/zh/', sel: '.book-cover' },
  { name: 'axiom-of-choice', url: 'https://changkun.de/axiom-of-choice/en/', zh: 'https://changkun.de/axiom-of-choice/', sel: '.book-cover' },
  { name: 'structural-limits', url: 'https://changkun.de/structural-limits/en/', zh: 'https://changkun.de/structural-limits/zh/', sel: '.book-cover' },
  { name: 'enacted-selves', url: 'https://changkun.de/enacted-selves/en/', zh: 'https://changkun.de/enacted-selves/zh/', sel: '.book-cover' },
  { name: 'aaai', url: 'https://aaai.latere.ai/en/', zh: 'https://aaai.latere.ai/zh/', sel: '.cv-front', css: flat },
  { name: 'under-the-hood', url: 'https://golang.design/under-the-hood/en/', zh: 'https://golang.design/under-the-hood/?lang=zh-cn', sel: 'img[src*="cover"]' },
  { name: 'bazel-for-go', url: drawn, zh: drawnZh, sel: '#bazel-for-go' },
  { name: 'modern-cpp', url: 'https://changkun.de/modern-cpp/en/', zh: 'https://changkun.de/modern-cpp/', key: 'mcpp-lang', sel: '.hero-cover img' },
  { name: 'running-a-business', url: 'https://changkun.de/running-a-business/en/', zh: 'https://changkun.de/running-a-business/zh/', sel: '.book-cover' },
  { name: 'swedish-tutorial', url: drawn, zh: drawnZh, sel: '#swedish-tutorial' },
  { name: 'german-tutorial', url: drawn, zh: drawnZh, sel: '#german-tutorial' },
];

const only = process.argv.slice(2);
const browser = await chromium.launch(process.env.CHROMIUM ? { executablePath: process.env.CHROMIUM } : {});

// open loads a book's page in the light theme at the given scale.
async function open(b, lang, scale) {
  const ctx = await browser.newContext({ viewport: { width: 1280, height: 1000 }, colorScheme: 'light', deviceScaleFactor: scale, locale: lang === 'zh' ? 'zh-CN' : 'en-US' });
  const p = await ctx.newPage();
  await p.addInitScript(([key, lang]) => {
    try {
      localStorage.setItem('theme', 'light');
      if (key) localStorage.setItem(key, lang);
    } catch (e) {}
  }, [b.key, lang]);
  const url = lang === 'zh' ? b.zh : b.url;
  await p.goto(url, { waitUntil: 'networkidle', timeout: 60000 });
  if (url.startsWith(drawn)) await p.waitForSelector('body[data-ready]');
  if (b.css) await p.addStyleTag({ content: b.css });
  await p.evaluate(() => document.fonts.ready);
  // Covers that draw themselves in finish before the photograph.
  await p.waitForTimeout(2500);
  return { ctx, p };
}

// toWebP scales a PNG to W pixels wide in the browser and encodes it.
async function toWebP(png) {
  const p = await browser.newPage();
  const url = await p.evaluate(async ([b64, W]) => {
    const img = new Image();
    img.src = 'data:image/png;base64,' + b64;
    await img.decode();
    const c = document.createElement('canvas');
    c.width = W;
    c.height = Math.round((img.height * W) / img.width);
    const g = c.getContext('2d');
    g.imageSmoothingQuality = 'high';
    g.drawImage(img, 0, 0, c.width, c.height);
    return [c.toDataURL('image/webp', 0.88), c.width, c.height];
  }, [png.toString('base64'), W]);
  await p.close();
  return url;
}

fs.mkdirSync(path.join(outDir, 'zh'), { recursive: true });
let html = fs.readFileSync(page, 'utf8');
for (const b of books) {
  if (only.length && !only.includes(b.name)) continue;
  for (const lang of ['en', 'zh']) {
    // Measure the cover at scale 1, then photograph it at the scale that
    // makes it W pixels wide, so its text is drawn at that size.
    let { ctx, p } = await open(b, lang, 1);
    const w = await p.locator(b.sel).first().evaluate((e) => e.getBoundingClientRect().width);
    await ctx.close();
    ({ ctx, p } = await open(b, lang, Math.max(1, W / w)));
    const box = await p.locator(b.sel).first().evaluate((e) => {
      e.scrollIntoView({ block: 'center' });
      const r = e.getBoundingClientRect();
      return { x: r.x, y: r.y, width: r.width, height: r.height };
    });
    const png = await p.screenshot({ clip: box, animations: 'disabled' });
    await ctx.close();
    const [url, pw, ph] = await toWebP(png);
    const bytes = Buffer.from(url.split(',')[1], 'base64');
    const file = (lang === 'zh' ? 'zh/' : '') + b.name + '.webp';
    fs.writeFileSync(path.join(outDir, file), bytes);
    const v = createHash('sha256').update(bytes).digest('hex').slice(0, 8);
    const src = `/books/covers/${file}?v=${v}`;
    const img = new RegExp(`<img class="book-cover" src="/books/covers/${b.name}\\.webp[^>]*>`);
    if (!img.test(html)) console.warn(`${b.name}: no <img> for it on the books page`);
    html = html.replace(img, (tag) => {
      const set = (name, value) => {
        const at = new RegExp(` ${name}="[^"]*"`);
        tag = at.test(tag) ? tag.replace(at, ` ${name}="${value}"`) : tag.replace(' alt=', ` ${name}="${value}" alt=`);
      };
      if (lang === 'zh') { set('data-zh-src', src); set('data-zh-height', ph); }
      else { set('src', src); set('width', pw); set('height', ph); }
      return tag;
    });
    console.log(`${file} ${pw}x${ph} ${(bytes.length / 1024).toFixed(1)} KB`);
  }
}
fs.writeFileSync(page, html);
await browser.close();
