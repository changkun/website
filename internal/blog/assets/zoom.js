// zoom: open a post's image large, to pinch, pan and zoom.
//
// A click or tap on an image in a post opens it over the page, as large as
// the screen allows, with its caption. Two fingers or the mouse wheel zoom
// in and out about the point between them, one finger or the mouse moves
// it, and a double tap or double click zooms in there or back out. The
// close button, Escape, or a tap beside the image closes it.
//
// The image is drawn at its zoomed size rather than scaled up, so a drawing
// stays sharp at any zoom. It keeps the filter the page gives it, which
// turns the drawings of the deep dives light on the dark theme. A figure's
// image sits in a link to its file, which still opens the file with a
// modifier key, and is all a reader without script gets. A figure whose
// drawing is written into the page opens as a copy of that drawing, so it
// keeps the page's font, and a drawing that moves opens as it is.
(function () {
  'use strict';
  var MAX = 8;        // the largest zoom, over the size that fits the screen
  var PAD = 16;       // pixels between the image and the edges
  var TAP = 10;       // pixels a finger may move and still tap
  var DOUBLE = 300;   // milliseconds between the taps of a double tap

  var box, img, caption, closer, opener;
  var pic;            // what the view shows: img, or a copy of a drawing
  var fitW, fitH;     // the image's size at a zoom of 1
  var scale, x, y;    // the zoom, and where the image's top left corner is
  var pointers = {};  // the fingers or mouse on the image, by pointer id
  var gesture = null; // what the pointers are doing, and where they began
  var lastTap = 0;
  var lastKind = '';  // the pointer type of the last press: touch zooms on taps

  function make(tag, cls, parent) {
    var n = document.createElement(tag);
    if (cls) n.className = cls;
    if (parent) parent.appendChild(n);
    return n;
  }

  function build() {
    box = make('div', 'zoom', document.body);
    box.setAttribute('role', 'dialog');
    box.setAttribute('aria-modal', 'true');
    box.hidden = true;
    img = pic = make('img', 'zoom-image', box);
    img.setAttribute('draggable', 'false');
    caption = make('p', 'zoom-caption', box);
    closer = make('button', 'zoom-close', box);
    closer.type = 'button';
    closer.setAttribute('aria-label', document.documentElement.lang === 'zh-CN' ? '关闭' : 'Close');
    closer.textContent = '×';
    closer.addEventListener('click', close);
    box.addEventListener('pointerdown', down);
    box.addEventListener('pointermove', move);
    box.addEventListener('pointerup', up);
    box.addEventListener('pointercancel', up);
    box.addEventListener('wheel', wheel, { passive: false });
    box.addEventListener('dblclick', function (e) {
      if (lastKind === 'mouse' && over(e.clientX, e.clientY)) toggle(e.clientX, e.clientY);
    });
    img.addEventListener('load', fit);
    window.addEventListener('resize', function () {
      if (box.hidden) return;
      if (scale > 1) draw();
      else fit();
    });
  }

  // over says whether the point (px, py) of the screen is on the image. The
  // events after a press go to the box, which captures the pointer, so
  // their target does not say.
  function over(px, py) {
    var r = pic.getBoundingClientRect();
    return px >= r.left && px <= r.right && py >= r.top && py <= r.bottom;
  }

  // zoomable says whether a click on node should open an image or a
  // figure's drawing, and which.
  function zoomable(node) {
    var link = node.closest && node.closest('.prose a.figure-zoom');
    var drawing = link && link.firstElementChild;
    if (drawing && drawing.localName === 'svg') return drawing;
    var im = node.closest && node.closest('.prose img');
    if (!im || im.hasAttribute('data-ifig') || im.closest('.ifig')) return null;
    var link = im.closest('a');
    if (link && !link.classList.contains('figure-zoom')) return null;
    if (im.naturalWidth && im.naturalWidth < 64) return null;
    return im;
  }

  function open(from) {
    if (!box) build();
    opener = from;
    var fig = from.closest('figure');
    var cap = fig && fig.querySelector('figcaption');
    caption.textContent = cap ? cap.textContent : '';
    caption.hidden = !caption.textContent;
    var alt = from.localName === 'svg' ? from.getAttribute('aria-label') || '' : from.alt;
    box.setAttribute('aria-label', alt || caption.textContent || 'Image');
    box.hidden = false;
    if (from.localName === 'svg') {
      pic = from.cloneNode(true);
      pic.setAttribute('class', 'zoom-image');
      box.insertBefore(pic, caption);
      img.hidden = true;
    } else {
      pic = img;
      img.hidden = false;
      img.alt = alt;
      img.src = from.currentSrc || from.src;
    }
    pic.style.filter = getComputedStyle(from).filter;
    if (pic !== img || img.complete) fit();
    document.addEventListener('keydown', key);
    closer.focus({ preventScroll: true });
  }

  function close() {
    box.hidden = true;
    img.removeAttribute('src');
    if (pic !== img) box.removeChild(pic);
    pic = img;
    pointers = {};
    gesture = null;
    document.removeEventListener('keydown', key);
    if (opener) opener.closest('a, img').focus({ preventScroll: true });
    opener = null;
  }

  function key(e) {
    if (e.key === 'Escape') close();
  }

  // fit sizes the image to the screen at a zoom of 1, centred. A drawing
  // may grow past its own size; a photo only up to it.
  function fit() {
    var drawn = pic !== img;
    var w = (drawn ? parseFloat(pic.getAttribute('width')) : img.naturalWidth) || 560;
    var h = (drawn ? parseFloat(pic.getAttribute('height')) : img.naturalHeight) || 360;
    var room = caption.hidden ? 0 : caption.offsetHeight + 8;
    var maxW = window.innerWidth - 2 * PAD, maxH = window.innerHeight - 2 * PAD - room;
    var k = Math.min(maxW / w, maxH / h);
    if (!drawn && !/\.svg(?:[?#]|$)/i.test(img.src)) k = Math.min(k, 1);
    fitW = w * k;
    fitH = h * k;
    scale = 1;
    x = (window.innerWidth - fitW) / 2;
    y = (window.innerHeight - room - fitH) / 2;
    draw();
  }

  // draw places the image, keeping it on screen: centred along a side it
  // does not fill, and with no gap at an edge along a side it does.
  function draw() {
    var w = fitW * scale, h = fitH * scale;
    var vw = window.innerWidth, vh = window.innerHeight;
    x = w <= vw ? (vw - w) / 2 : Math.min(0, Math.max(vw - w, x));
    if (h > vh) y = Math.min(0, Math.max(vh - h, y));
    else if (scale > 1) y = (vh - h) / 2;
    pic.style.width = w + 'px';
    pic.style.height = h + 'px';
    pic.style.transform = 'translate(' + x + 'px,' + y + 'px)';
    box.classList.toggle('zoomed', scale > 1);
  }

  // zoomAt zooms by factor about the point (px, py) of the screen, which
  // stays where it is.
  function zoomAt(px, py, factor) {
    var next = Math.min(MAX, Math.max(1, scale * factor));
    var k = next / scale;
    x = px - (px - x) * k;
    y = py - (py - y) * k;
    scale = next;
    draw();
  }

  function toggle(px, py) {
    if (scale > 1) {
      fit();
    } else {
      zoomAt(px, py, 2.5);
    }
  }

  function wheel(e) {
    e.preventDefault();
    // A pinch on a trackpad comes as a wheel with ctrlKey, in small steps.
    var rate = e.deltaMode ? 0.05 : e.ctrlKey ? 0.01 : 0.002;
    zoomAt(e.clientX, e.clientY, Math.exp(-e.deltaY * rate));
  }

  function list() {
    return Object.keys(pointers).map(function (k) { return pointers[k]; });
  }

  function begin() {
    var p = list();
    if (p.length >= 2) {
      gesture = {
        kind: 'pinch',
        d: Math.hypot(p[1].x - p[0].x, p[1].y - p[0].y) || 1,
        mx: (p[0].x + p[1].x) / 2, my: (p[0].y + p[1].y) / 2
      };
    } else if (p.length === 1) {
      gesture = gesture && gesture.kind === 'pinch'
        ? { kind: 'pan', x: p[0].x, y: p[0].y, moved: true }
        : { kind: 'pan', x: p[0].x, y: p[0].y, sx: p[0].x, sy: p[0].y, moved: false, onImage: p[0].onImage };
    } else {
      gesture = null;
    }
  }

  function down(e) {
    if (e.target === closer) return;
    lastKind = e.pointerType;
    if (e.pointerType === 'mouse' && e.button !== 0) return;
    try { box.setPointerCapture(e.pointerId); } catch (err) {}
    pointers[e.pointerId] = { x: e.clientX, y: e.clientY, onImage: over(e.clientX, e.clientY) };
    begin();
    e.preventDefault();
  }

  function move(e) {
    var p = pointers[e.pointerId];
    if (!p || !gesture) return;
    p.x = e.clientX;
    p.y = e.clientY;
    var ps = list();
    if (gesture.kind === 'pinch' && ps.length >= 2) {
      var d = Math.hypot(ps[1].x - ps[0].x, ps[1].y - ps[0].y) || 1;
      var mx = (ps[0].x + ps[1].x) / 2, my = (ps[0].y + ps[1].y) / 2;
      x += mx - gesture.mx;
      y += my - gesture.my;
      zoomAt(mx, my, d / gesture.d);
      gesture.d = d;
      gesture.mx = mx;
      gesture.my = my;
    } else if (gesture.kind === 'pan') {
      if (!gesture.moved && Math.hypot(p.x - gesture.sx, p.y - gesture.sy) > TAP) gesture.moved = true;
      if (gesture.moved) {
        x += p.x - gesture.x;
        y += p.y - gesture.y;
        draw();
      }
      gesture.x = p.x;
      gesture.y = p.y;
    }
  }

  function up(e) {
    var p = pointers[e.pointerId];
    if (!p) return;
    var g = gesture;
    delete pointers[e.pointerId];
    begin();
    if (e.type !== 'pointerup' || !g || g.kind !== 'pan' || g.moved || list().length) return;
    // A tap: beside the image it closes, on the image a second one soon
    // after zooms. A mouse zooms on dblclick instead.
    if (!g.onImage) {
      close();
    } else if (e.pointerType !== 'mouse') {
      var now = Date.now();
      if (now - lastTap < DOUBLE) {
        lastTap = 0;
        toggle(p.x, p.y);
      } else {
        lastTap = now;
      }
    }
  }

  document.addEventListener('click', function (e) {
    if (e.defaultPrevented || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
    var im = zoomable(e.target);
    if (!im) return;
    e.preventDefault();
    open(im);
  });
})();
