// covers.mjs renders the cover images of the books page into
// static/books/covers/, one WebP per book, and points the page at them.
//
// A book whose site shows a cover is photographed from that site, so the
// books page shows what a reader finds after the click. A book without one
// gets the cover drawn for it in drawn.html. After writing the images, the
// script sets each cover's <img> in static/books/index.html to the file's
// size and to a ?v= of its content, so a changed cover reaches browsers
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

// The width of every image in pixels: three device pixels for each CSS
// pixel of a cover on a phone's two-book shelf (about 150px), and more
// than two for the widest cover elsewhere.
const W = 450;

// The English landing page of each book, and the element that is its cover,
// in the order of the books page.
// flat lays a cover drawn as a turning 3D book flat for the photograph.
const flat = `.cv-book, .cv-l { transform: none !important; }
  .cv-spine, .cv-pages, .cv-back, .cv-sheen, .cv-shadow { display: none !important; }`;
const books = [
  { name: 'scalable-oversight', url: 'https://changkun.de/scalable-oversight/en/', sel: '.book-cover' },
  { name: 'alignbook', url: 'https://changkun.de/alignbook/', sel: '.book-cover' },
  { name: 'minterp', url: drawn, sel: '#minterp' },
  { name: 'minllm', url: drawn, sel: '#minllm' },
  { name: 'unverifiable-world', url: 'https://changkun.de/unverifiable-world/', sel: '.cv' },
  { name: 'consensus-theories', url: 'https://changkun.de/consensus-theories/en/', sel: '.book-cover' },
  { name: 'public-relations', url: 'https://changkun.de/public-relations/en/', sel: '.book-cover' },
  { name: 'agent-eval', url: 'https://changkun.de/agent-eval/zh/', sel: '.book-cover' },
  { name: 'bobook', url: 'https://changkun.de/bobook/', sel: '.book-cover' },
  { name: 'axiom-of-choice', url: 'https://changkun.de/axiom-of-choice/en/', sel: '.book-cover' },
  { name: 'aaai', url: 'https://aaai.latere.ai/en/', sel: '.cv-front', css: flat },
  { name: 'under-the-hood', url: 'https://golang.design/under-the-hood/en/', sel: 'img[src*="cover"]' },
  { name: 'bazel-for-go', url: drawn, sel: '#bazel-for-go' },
  { name: 'modern-cpp', url: 'https://changkun.de/modern-cpp/', sel: '.hero-cover img' },
  { name: 'swedish-tutorial', url: drawn, sel: '#swedish-tutorial' },
  { name: 'german-tutorial', url: drawn, sel: '#german-tutorial' },
];

const only = process.argv.slice(2);
const browser = await chromium.launch(process.env.CHROMIUM ? { executablePath: process.env.CHROMIUM } : {});

// open loads a book's page in the light theme at the given scale.
async function open(b, scale) {
  const ctx = await browser.newContext({ viewport: { width: 1280, height: 1000 }, colorScheme: 'light', deviceScaleFactor: scale });
  const p = await ctx.newPage();
  await p.addInitScript(() => { try { localStorage.setItem('theme', 'light'); } catch (e) {} });
  await p.goto(b.url, { waitUntil: 'networkidle', timeout: 60000 });
  if (b.url === drawn) await p.waitForSelector('body[data-ready]');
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

fs.mkdirSync(outDir, { recursive: true });
let html = fs.readFileSync(page, 'utf8');
for (const b of books) {
  if (only.length && !only.includes(b.name)) continue;
  // Measure the cover at scale 1, then photograph it at the scale that
  // makes it W pixels wide, so its text is drawn at that size.
  let { ctx, p } = await open(b, 1);
  const w = await p.locator(b.sel).first().evaluate((e) => e.getBoundingClientRect().width);
  await ctx.close();
  ({ ctx, p } = await open(b, Math.max(1, W / w)));
  const box = await p.locator(b.sel).first().evaluate((e) => {
    e.scrollIntoView({ block: 'center' });
    const r = e.getBoundingClientRect();
    return { x: r.x, y: r.y, width: r.width, height: r.height };
  });
  const png = await p.screenshot({ clip: box, animations: 'disabled' });
  await ctx.close();
  const [url, pw, ph] = await toWebP(png);
  const bytes = Buffer.from(url.split(',')[1], 'base64');
  fs.writeFileSync(path.join(outDir, b.name + '.webp'), bytes);
  const v = createHash('sha256').update(bytes).digest('hex').slice(0, 8);
  const img = new RegExp(`src="/books/covers/${b.name}\\.webp[^"]*" width="\\d+" height="\\d+"`);
  if (!img.test(html)) console.warn(`${b.name}: no <img> for it on the books page`);
  html = html.replace(img, `src="/books/covers/${b.name}.webp?v=${v}" width="${pw}" height="${ph}"`);
  console.log(`${b.name}.webp ${pw}x${ph} ${(bytes.length / 1024).toFixed(1)} KB`);
}
fs.writeFileSync(page, html);
await browser.close();
