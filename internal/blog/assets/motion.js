// motion: figures that move, played from keyframes beside their drawing.
//
// The ideas pipeline publishes a figure that moves as a drawing,
// fig-N.en.svg and fig-N.zh.svg, and its keyframes, fig-N.motion.json:
// data that set attributes of the drawing's elements, by id, frame by
// frame. The blog draws the figure as an image, marked data-motion with
// the address of the keyframes; feeds, list pages and readers without
// script keep that image. On an idea's page this script fetches the
// drawing and the keyframes, cleans the drawing again, puts it in place
// of the image, and plays it with the controls of ifig.js: in a loop with
// play, pause and step buttons, or from a slider. Any failure leaves the
// image.
//
// It is a file of its own, beside ifig.js rather than in it: ifig.js is
// the kit every figure script uses, while this is the one player of
// published keyframes, loaded only on pages that have them.
(function () {
  'use strict';
  var ifig = window.ifig;
  if (!ifig || !window.fetch || !window.DOMParser || !window.IntersectionObserver) return;
  var SVG = 'http://www.w3.org/2000/svg';
  var XLINK = 'http://www.w3.org/1999/xlink';

  // The drawing is checked as internal/ideas/svg.go checks it: only these
  // elements and attributes, href only to an element of the drawing, and
  // url() only to one.
  var ELEMENTS = set('svg g defs path rect circle ellipse line polyline polygon text tspan textPath ' +
    'marker linearGradient radialGradient stop clipPath mask');
  var ATTRIBUTES = set(
    'fill fill-opacity fill-rule stroke stroke-width stroke-opacity stroke-linecap stroke-linejoin ' +
    'stroke-miterlimit stroke-dasharray stroke-dashoffset opacity color display visibility overflow ' +
    'clip-path clip-rule mask marker-start marker-mid marker-end paint-order vector-effect ' +
    'shape-rendering text-rendering font-family font-size font-weight font-style font-variant ' +
    'letter-spacing word-spacing text-anchor text-decoration dominant-baseline alignment-baseline ' +
    'baseline-shift writing-mode stop-color stop-opacity ' +
    'id x y x1 y1 x2 y2 cx cy r rx ry fx fy fr width height d points transform pathLength ' +
    'dx dy rotate textLength lengthAdjust startOffset offset viewBox preserveAspectRatio ' +
    'gradientUnits gradientTransform spreadMethod clipPathUnits maskUnits maskContentUnits ' +
    'markerWidth markerHeight markerUnits refX refY orient href xml:space role aria-label');
  // The attributes keyframes may set, as internal/ideas/motion.go allows.
  var MOVING = set('transform x y cx cy x1 y1 x2 y2 stroke-dashoffset r rx ry width height ' +
    'stroke-width opacity fill-opacity stroke-opacity points d fill stroke stroke-dasharray visibility');
  // What an attribute the drawing leaves out amounts to, to move from.
  var DEFAULTS = {
    opacity: '1', 'fill-opacity': '1', 'stroke-opacity': '1', 'stroke-dashoffset': '0',
    x: '0', y: '0', cx: '0', cy: '0', x1: '0', y1: '0', x2: '0', y2: '0', visibility: 'visible'
  };
  var MAX_FRAMES = 24, MAX_VALUE = 4096;
  var NUM = /[-+]?(?:\d+\.?\d*|\.\d+)(?:[eE][-+]?\d+)?/g;
  var LOCAL_URL = /url\(\s*['"]?#([A-Za-z_][\w.:-]*)['"]?\s*\)/g;
  var mounted = 0;

  function set(words) {
    var o = Object.create(null);
    words.split(/\s+/).forEach(function (w) { if (w) o[w] = true; });
    return o;
  }

  function own(o, k) { return Object.prototype.hasOwnProperty.call(o, k); }

  // safe says whether an attribute's value refers to nothing outside the
  // drawing and carries nothing a browser could run.
  function safe(v) {
    var c = v.toLowerCase().replace(/\s+/g, '');
    if (/\\|<|javascript:|vbscript:|expression\(|@import/.test(c)) return false;
    return c.replace(/url\(['"]?#[a-z_][\w.:-]*['"]?\)/g, '').indexOf('url(') < 0;
  }

  // clean keeps of node, an element of a parsed drawing, only what the
  // lists allow, and returns it, or null if node is not allowed at all.
  function clean(node) {
    if (node.namespaceURI !== SVG || !ELEMENTS[node.localName]) return null;
    Array.prototype.slice.call(node.attributes).forEach(function (a) {
      var name = a.namespaceURI === XLINK && a.localName === 'href' ? 'href' : a.name;
      var keep = ATTRIBUTES[name] && !/^on/i.test(name) && safe(a.value) &&
        (name !== 'href' || /^#[A-Za-z_][\w.:-]*$/.test(a.value));
      if (!keep || name !== a.name) node.removeAttributeNode(a);
      if (keep && name !== a.name) node.setAttribute('href', a.value);
    });
    Array.prototype.slice.call(node.childNodes).forEach(function (c) {
      if (c.nodeType === 3) return;
      if (c.nodeType !== 1 || !clean(c)) node.removeChild(c);
    });
    return node;
  }

  // drawing parses text, an SVG document, cleans it, and gives its ids a
  // prefix of their own, so that two figures on a page, or the English and
  // the Chinese drawing of one, never share one; references follow. It
  // returns the root and the elements by their ids as drawn.
  function drawing(text, prefix) {
    var doc = new DOMParser().parseFromString(text, 'image/svg+xml');
    var root = doc.documentElement;
    if (doc.getElementsByTagName('parsererror').length || !root || root.localName !== 'svg' || !clean(root)) {
      throw new Error('the drawing does not parse');
    }
    var ids = Object.create(null);
    var all = [root].concat(Array.prototype.slice.call(root.querySelectorAll('*')));
    all.forEach(function (n) {
      var id = n.getAttribute('id');
      if (!id) return;
      n.setAttribute('id', prefix + id);
      if (n === root) return; // the root never moves
      ids[id] = own(ids, id) ? null : n; // two elements with one id: neither moves
    });
    all.forEach(function (n) {
      Array.prototype.slice.call(n.attributes).forEach(function (a) {
        if (a.name === 'href') n.setAttribute('href', '#' + prefix + a.value.slice(1));
        else if (a.value.indexOf('url(') >= 0) n.setAttribute(a.name, relink(a.value, prefix));
      });
    });
    // Adopted rather than copied, the elements stay the ones in ids.
    return { root: document.adoptNode(root), ids: ids, prefix: prefix };
  }

  function relink(v, prefix) {
    return v.replace(LOCAL_URL, function (m, id) { return 'url(#' + prefix + id + ')'; });
  }

  // keyframes checks m, the keyframes as parsed, against the drawing's
  // elements, and returns the attributes any frame sets, as keys, each an
  // element and an attribute, and for each frame a state: the value of
  // each key at that frame, which is the last a frame up to it set, or the
  // drawing's own. Internal/ideas/motion.go reads frames the same way.
  function keyframes(m, d) {
    if (!m || (m.control !== 'play' && m.control !== 'slider')) throw new Error('no control');
    var frames = m.frames;
    if (!Array.isArray(frames) || frames.length < 2 || frames.length > MAX_FRAMES) throw new Error('no frames');
    var keys = [], seen = Object.create(null);
    frames.forEach(function (f) {
      if (!f || typeof f.set !== 'object' || f.set === null) throw new Error('a frame sets nothing');
      Object.keys(f.set).forEach(function (id) {
        var el = own(d.ids, id) && d.ids[id];
        if (!el || typeof f.set[id] !== 'object' || f.set[id] === null) throw new Error('no element ' + id);
        Object.keys(f.set[id]).forEach(function (attr) {
          var v = f.set[id][attr];
          if (!MOVING[attr] || typeof v !== 'string' || v.length > MAX_VALUE || !safe(v)) {
            throw new Error(id + ' cannot take ' + attr);
          }
          var known = true;
          v.replace(LOCAL_URL, function (x, ref) { known = known && own(d.ids, ref); return x; });
          if (!known) throw new Error(id + ': ' + attr + ' names no element');
          if (!seen[id + ' ' + attr]) {
            seen[id + ' ' + attr] = true;
            var base = el.getAttribute(attr);
            keys.push({ id: id, el: el, attr: attr, base: base === null ? (DEFAULTS[attr] || null) : base });
          }
        });
      });
    });
    var cur = keys.map(function (k) { return k.base; });
    var states = frames.map(function (f) {
      keys.forEach(function (k, i) {
        var s = f.set[k.id];
        if (s && own(s, k.attr)) cur[i] = relink(s[k.attr].trim(), d.prefix);
      });
      return cur.slice();
    });
    // jumps[j][i] is whether key i jumps on the way into frame j, rather
    // than moving there. A list that is not one of ids the frame sets is
    // left out as a whole.
    var jumps = frames.map(function (f) {
      var ids = f.jump;
      var ok = Array.isArray(ids) && ids.length <= 64 && ids.every(function (id) {
        return typeof id === 'string' && own(f.set, id);
      });
      return keys.map(function (k) { return ok && ids.indexOf(k.id) >= 0; });
    });
    return { keys: keys, states: states, jumps: jumps };
  }

  // identity is the transform that leaves an element as it is, written
  // with the functions of t, to move from or to.
  function identity(t) {
    return t.replace(/(translate|scale|rotate|skewX|skewY|matrix)\s*\(([^)]*)\)/g, function (m, fn, args) {
      var n = args.match(NUM) || [];
      if (fn === 'scale') return 'scale(' + n.map(function () { return 1; }).join(' ') + ')';
      if (fn === 'matrix') return 'matrix(1 0 0 1 0 0)';
      if (fn === 'rotate') return 'rotate(' + ['0'].concat(n.slice(1)).join(' ') + ')';
      return fn + '(' + n.map(function () { return 0; }).join(' ') + ')';
    });
  }

  function hex(v) {
    var m = /^#([0-9a-f]{3}|[0-9a-f]{6})$/i.exec(v.trim());
    if (!m) return null;
    var h = m[1].length === 3 ? m[1].replace(/./g, '$&$&') : m[1];
    return [0, 2, 4].map(function (i) { return parseInt(h.substr(i, 2), 16); });
  }

  function round(x) { return String(Math.round(x * 1000) / 1000); }

  // mix is the value of attr part way, t from 0 to 1, from a to b. Numbers
  // move when both values have the same form, and colours written in hex
  // blend; anything else switches halfway, as does path data with arcs,
  // whose flags cannot take a value between.
  function mix(attr, a, b, t) {
    if (a === b || t <= 0) return a;
    if (t >= 1) return b;
    if (attr === 'transform') {
      if (!a && b) a = identity(b);
      if (!b && a) b = identity(a);
    }
    var half = t < 0.5 ? a : b;
    if (a === null || b === null || attr === 'visibility') return half;
    if (attr === 'fill' || attr === 'stroke') {
      var ca = hex(a), cb = hex(b);
      if (!ca || !cb) return half;
      return '#' + ca.map(function (c, i) {
        return ('0' + Math.round(c + (cb[i] - c) * t).toString(16)).slice(-2);
      }).join('');
    }
    if (attr === 'd' && /[aA]/.test(a + b)) return half;
    var na = [], nb = [];
    var sa = a.replace(NUM, function (x) { na.push(+x); return '\u0000'; });
    var sb = b.replace(NUM, function (x) { nb.push(+x); return '\u0000'; });
    if (!na.length || na.length !== nb.length || sa.replace(/[\s,]+/g, '') !== sb.replace(/[\s,]+/g, '')) return half;
    var i = 0;
    return sa.replace(/\u0000/g, function () { var x = na[i] + (nb[i] - na[i]) * t; i++; return round(x); });
  }

  function ease(t) { return t < 0.5 ? 4 * t * t * t : 1 - Math.pow(-2 * t + 2, 3) / 2; }

  function number(v, lo, hi, dflt) {
    return typeof v === 'number' && isFinite(v) && v >= lo && v <= hi ? v : dflt;
  }

  function langOf(node) {
    var block = node.closest('.lang-en, .lang-zh');
    return block && block.classList.contains('lang-zh') ? 'zh' : 'en';
  }

  function textOf(label, lang) {
    if (!label || typeof label !== 'object') return '';
    var s = label[lang] || label.en || '';
    return typeof s === 'string' ? s : '';
  }

  // play builds the figure in fig from the drawing and the keyframes, or
  // throws, leaving the page for the caller to restore.
  function play(fig, img, svgText, m) {
    var prefix = 'motion' + (++mounted) + '-';
    var d = drawing(svgText, prefix);
    var k = keyframes(m, d), keys = k.keys, states = k.states, jumps = k.jumps;
    var lang = langOf(fig);
    var T = function (en, zh) { return lang === 'zh' ? zh : en; };
    var frames = m.frames, n = frames.length;

    var stage = ifig.el('div', { class: 'motion-stage' });
    var root = d.root;
    var width = parseFloat(root.getAttribute('width'));
    root.removeAttribute('width');
    root.removeAttribute('height');
    root.setAttribute('role', 'img');
    root.setAttribute('aria-label', img.getAttribute('alt') || '');
    if (width > 0) stage.style.maxWidth = width + 'px';
    stage.appendChild(root);
    // A click opens the drawing large, as a click on the image did.
    stage.addEventListener('click', function () { img.click(); });

    var steps = ifig.el('div', { class: 'motion-steps' });
    var labels = frames.map(function (f) { return ifig.el('span', { text: textOf(f.label, lang) }, steps); });
    var controls = ifig.el('div', { class: 'ifig-controls' });

    var shown = -1;
    function label(i) {
      if (i === shown) return;
      if (shown >= 0) labels[shown].classList.remove('on');
      labels[i].classList.add('on');
      shown = i;
    }
    // apply shows the drawing at t of the way from frame i to frame j. What
    // jumps on the way into frame j takes its new value at cut.
    function apply(i, j, t, cut) {
      keys.forEach(function (k, x) {
        var v = jumps[j][x] && i !== j ? (t < cut ? states[i][x] : states[j][x]) : mix(k.attr, states[i][x], states[j][x], t);
        if (v === null) k.el.removeAttribute(k.attr);
        else k.el.setAttribute(k.attr, v);
      });
    }

    if (m.control === 'slider') {
      var s = m.slider || {};
      var min = number(s.min, -1e6, 1e6, NaN), max = number(s.max, -1e6, 1e6, NaN), step = number(s.step, 1e-9, 1e6, NaN);
      var at = frames.map(function (f) { return number(f.at, min, max, NaN); });
      if (!(min < max) || !(step > 0) || at.some(function (a, i) { return isNaN(a) || (i && a <= at[i - 1]); })) {
        throw new Error('the slider does not fit its frames');
      }
      var unit = typeof s.unit === 'string' ? s.unit : '';
      var digits = (String(step).split('.')[1] || '').length;
      var setAt = function (v) {
        var i = 0;
        while (i < n - 2 && v > at[i + 1]) i++;
        var t = (v - at[i]) / (at[i + 1] - at[i]);
        apply(i, i + 1, Math.max(0, Math.min(1, t)), 0.5);
        var near = i;
        at.forEach(function (a, k) { if (Math.abs(a - v) < Math.abs(at[near] - v)) near = k; });
        label(near);
      };
      ifig.slider(controls, {
        label: textOf(s.label, lang), min: min, max: max, step: step, value: at[0],
        format: function (v) { return v.toFixed(digits) + (unit ? (/^[%°×]$/.test(unit) ? '' : ' ') + unit : ''); },
        onInput: setAt
      });
      setAt(at[0]);
    } else {
      var duration = number(m.duration, 0.2, 5, 0.8), hold = number(m.hold, 0, 10, 1.5);
      var cur = 0, moving = false, clock = 0;
      var readout = ifig.el('span', { class: 'ifig-readout' });
      var show = function (i) {
        apply(i, i, 0, 0);
        label(i);
        readout.textContent = (i + 1) + ' / ' + n;
      };
      var go = function (i) {
        player.set(false);
        cur = (i + n) % n;
        moving = false;
        clock = 0;
        show(cur);
      };
      var loop = ifig.loop(stage, function (dt) {
        clock += dt;
        if (!moving) {
          // The last frame stays twice as long, then the figure starts over.
          if (clock < (cur === n - 1 ? 2 * hold : hold)) return true;
          clock = 0;
          if (cur === n - 1) { cur = 0; show(0); return true; }
          moving = true;
          label(cur + 1);
          readout.textContent = (cur + 2) + ' / ' + n;
        }
        var t = Math.min(clock / duration, 1);
        // What jumps does so as the move begins, with the label.
        apply(cur, cur + 1, ease(t), 0);
        if (t >= 1) { cur++; moving = false; clock = 0; }
        return true;
      });
      var player = ifig.player(controls, T, function (on) { if (on) loop.start(true); else loop.stop(); });
      var back = ifig.button(controls, '‹', function () { go(cur - (moving ? 0 : 1)); });
      // While a move runs, the label and the count already name the frame
      // it moves to: a step goes on from that frame, or back to the one
      // before it.
      var next = ifig.button(controls, '›', function () { go(cur + (moving ? 2 : 1)); });
      back.setAttribute('aria-label', T('Previous step', '上一步'));
      next.setAttribute('aria-label', T('Next step', '下一步'));
      controls.appendChild(readout);
      show(0);
      if (!player.playing()) loop.stop();
    }

    if (!frames.some(function (f) { return textOf(f.label, lang); })) steps = null;
    var anchor = img.closest('a.figure-zoom') || img;
    fig.insertBefore(stage, anchor);
    if (steps) fig.insertBefore(steps, anchor);
    fig.insertBefore(controls, anchor);
    anchor.style.display = 'none';
    fig.classList.add('motion');
    return [stage, steps, controls];
  }

  function get(url, json) {
    return fetch(url, { credentials: 'same-origin' }).then(function (r) {
      if (!r.ok) throw new Error(url + ': ' + r.status);
      return json ? r.json() : r.text();
    });
  }

  // local says whether url is an address of this site.
  function local(url) {
    try { return new URL(url, location.href).origin === location.origin; } catch (e) { return false; }
  }

  function mount() {
    var figs = document.querySelectorAll('.prose figure[data-motion]');
    Array.prototype.forEach.call(figs, function (fig) {
      var img = fig.querySelector('img');
      var src = img && img.getAttribute('src');
      var keys = fig.getAttribute('data-motion');
      if (!src || !local(src) || !local(keys) || fig.hasAttribute('data-motion-on')) return;
      fig.setAttribute('data-motion-on', '');
      Promise.all([get(src, false), get(keys, true)]).then(function (got) {
        var added = [];
        try {
          added = play(fig, img, got[0], got[1]);
        } catch (e) {
          Array.prototype.forEach.call(fig.querySelectorAll('.motion-stage, .motion-steps, .ifig-controls'), function (n) { n.remove(); });
          var a = img.closest('a.figure-zoom') || img;
          a.style.display = '';
          fig.classList.remove('motion');
          throw e;
        }
        return added;
      }).catch(function (e) {
        if (window.console) console.error('motion: ' + src + ': ' + e.message);
      });
    });
  }

  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', mount);
  else mount();
})();
