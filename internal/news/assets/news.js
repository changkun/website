// Playing in place, saving and voting without a reload, the filters, the
// keyboard, and the preview on the Settings page. Every page works without
// it, except that videos then open at their own site.
(function () {
  'use strict';
  var $ = function (s, el) { return (el || document).querySelector(s); };
  var all = function (s, el) { return Array.prototype.slice.call((el || document).querySelectorAll(s)); };

  // The theme button: a click is a choice; until then the page follows the
  // system.
  var root = document.documentElement;
  $('.theme-toggle').addEventListener('click', function () {
    var t = root.getAttribute('data-theme') === 'dark' ? 'light' : 'dark';
    root.setAttribute('data-theme', t);
    try { localStorage.setItem('theme', t); } catch (e) {}
  });

  // What the server is doing, until it has made another list; then the page
  // is stale. It is not loaded again while something plays.
  var doing = $('#doing');
  function poll() {
    if (document.hidden) return;
    fetch('/news/status').then(function (r) { return r.json(); }).then(function (s) {
      doing.hidden = !s.doing;
      $('.what', doing).textContent = s.doing;
      var plays = $('.player') || all('audio').some(function (a) { return !a.paused; });
      if (s.lists !== doing.dataset.lists && !s.doing && !plays && $('[data-reload]')) location.reload();
    }).catch(function () {});
  }
  setInterval(poll, doing.hidden ? 15000 : 1500);

  function post(form, button) {
    var data = new URLSearchParams(new FormData(form));
    if (button && button.name) data.set(button.name, button.value);
    return fetch(form.getAttribute('action'), { method: 'POST', body: data, headers: { 'X-Script': '1' } }).then(function (r) {
      if (!r.ok) throw new Error(r.status);
      return r;
    });
  }

  // Playing: the player's site is contacted only after a click.
  function play(button) {
    var item = button.closest('.item');
    var old = $('.player', item);
    if (old) { old.remove(); return; }
    all('.player').forEach(function (p) { p.remove(); });
    var box = document.createElement('div');
    box.className = 'player';
    var el;
    if (button.dataset.embed) {
      el = document.createElement('iframe');
      var at = new URL(button.dataset.embed);
      at.searchParams.set('autoplay', '1');
      el.src = at.href;
      el.allow = 'autoplay; fullscreen; encrypted-media; picture-in-picture';
      el.allowFullscreen = true;
      el.referrerPolicy = 'strict-origin-when-cross-origin'; // YouTube refuses to play without one
      el.title = button.getAttribute('aria-label');
    } else {
      el = document.createElement('video');
      el.src = button.dataset.video;
      el.controls = el.autoplay = true;
    }
    box.appendChild(el);
    $('.body', item).appendChild(box);
  }

  // A picture that cannot be had leaves no gap.
  all('.thumb img, .pic img').forEach(function (img) {
    var gone = function () {
      var t = img.closest('.thumb, .pic');
      if (t.tagName === 'A') t.remove(); else { img.remove(); t.classList.add('bare'); }
    };
    if (img.complete && !img.naturalWidth) gone(); else img.addEventListener('error', gone);
  });

  document.addEventListener('click', function (e) {
    var b = e.target.closest('button');
    if (!b) return;
    if (b.classList.contains('thumb')) return play(b);
    if (b.classList.contains('why')) {
      var r = $('.reasons', b.closest('.body'));
      r.hidden = !r.hidden;
      b.setAttribute('aria-expanded', String(!r.hidden));
      return;
    }
    if (b.dataset.show !== undefined) {
      all('[data-show]').forEach(function (x) { x.setAttribute('aria-pressed', String(x === b)); });
      all('.item').forEach(function (i) { i.hidden = !!b.dataset.show && i.dataset.kind !== b.dataset.show; });
      // A topic counts what is shown of it, and is gone if that is nothing.
      all('.topic-list').forEach(function (list) {
        var n = all('.item', list).filter(function (i) { return !i.hidden; }).length;
        var link = $('.topics a[href="#' + list.id + '"]');
        list.hidden = !n;
        if (!link) return;
        link.hidden = !n;
        $('.n', link).textContent = $('h2 .n', list).textContent = n;
      });
      mark();
    }
  });

  // The topic that is being read is marked among the topics.
  var topics = $('.topics'), marking = false;
  function mark() {
    marking = false;
    if (!topics) return;
    var line = parseFloat(getComputedStyle(root).scrollPaddingTop) + 8;
    var lists = all('.topic-list').filter(function (l) { return !l.hidden; });
    var now = lists.filter(function (l) { return l.getBoundingClientRect().top <= line; }).pop();
    if (now && innerHeight + scrollY >= root.scrollHeight - 2) {
      // At the end of the page the last ones cannot come up to the line.
      var wanted = lists.filter(function (l) { return '#' + l.id === location.hash; })[0];
      now = wanted && lists.indexOf(wanted) > lists.indexOf(now) ? wanted : now;
    }
    all('a', topics).forEach(function (a) {
      var on = !!now && a.getAttribute('href') === '#' + now.id;
      if (on === a.hasAttribute('aria-current')) return;
      if (!on) return a.removeAttribute('aria-current');
      a.setAttribute('aria-current', 'true');
      // In the row, what is marked is in sight.
      topics.scrollTo({ left: a.offsetLeft - (topics.clientWidth - a.offsetWidth) / 2 });
    });
  }
  function marked() {
    if (!marking) { marking = true; requestAnimationFrame(mark); }
  }
  function measure() {
    root.style.setProperty('--topics', topics.offsetHeight + 'px');
    marked();
  }
  if (topics) {
    addEventListener('scroll', marked, { passive: true });
    addEventListener('hashchange', marked); // at the end of the page a chosen topic may scroll nothing
    new ResizeObserver(measure).observe(topics);
  }

  // The button keeps its size while the server looks, so the box stays put.
  function looking(go, on) {
    go.classList.toggle('busy', on);
    go.disabled = on;
    if (on) go.setAttribute('aria-label', 'Looking'); else go.removeAttribute('aria-label');
  }

  document.addEventListener('submit', function (e) {
    var form = e.target, b = e.submitter;
    if (form.classList.contains('acts') && b) {
      e.preventDefault();
      var on = b.getAttribute('aria-pressed') !== 'true';
      post(form, b).then(function () {
        if (b.classList.contains('save')) {
          b.value = on ? 'unsave' : 'save';
          b.textContent = on ? 'Saved' : 'Save';
        } else {
          all('button[name=do]:not(.save)', form).forEach(function (x) { x.setAttribute('aria-pressed', 'false'); });
        }
        b.setAttribute('aria-pressed', String(on));
      }).catch(function () { b.textContent = 'Not kept, try again'; });
      return;
    }
    if (form.dataset.add !== undefined) {
      e.preventDefault();
      b.disabled = true;
      post(form, b).then(function () {
        b.textContent = 'Added';
        poll();
      }).catch(function () { b.disabled = false; b.textContent = 'Not added, try again'; });
      return;
    }
    if (form.classList.contains('find')) {
      looking($('button', form), true);
    }
  });
  window.addEventListener('pageshow', function () {
    var go = $('.find button');
    if (go) looking(go, false);
  });

  // Enter looks for the source; Shift and Enter starts another line.
  var q = $('.find textarea');
  if (q) q.addEventListener('keydown', function (e) {
    if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) { e.preventDefault(); q.form.requestSubmit(); }
  });

  document.addEventListener('input', function (e) {
    var out = e.target.type === 'range' && e.target.parentNode.querySelector('output');
    if (out) out.textContent = e.target.value;
  });
  document.addEventListener('change', function (e) {
    if (e.target.dataset.auto === undefined) return;
    var el = e.target, out = el.parentNode.querySelector('output');
    post(el.form).then(function () {
      if (el.type === 'checkbox') out.textContent = '';
    }).catch(function () {
      if (el.type === 'checkbox') el.checked = !el.checked; // it shows what is kept
      out.textContent = 'not saved';
    });
  });

  // j and k move, o opens, s saves, p plays.
  var at = -1;
  document.addEventListener('keydown', function (e) {
    if (e.metaKey || e.ctrlKey || e.altKey || /^(INPUT|TEXTAREA|SELECT)$/.test(e.target.tagName)) return;
    var items = all('.item').filter(function (i) { return !i.hidden; });
    if (!items.length) return;
    if (e.key === 'j' || e.key === 'k') {
      if (items[at]) items[at].classList.remove('sel');
      at = Math.max(0, Math.min(items.length - 1, at + (e.key === 'j' ? 1 : -1)));
      items[at].classList.add('sel');
      items[at].scrollIntoView({ block: 'nearest' });
      return;
    }
    var it = items[at];
    if (!it) return;
    var target = { o: 'h3 a', s: '.save', p: 'button.thumb' }[e.key];
    var el = target && $(target, it);
    if (el) el.click();
  });

  // Settings: the preview follows the form.
  var form = $('#settings');
  if (!form) return;
  var box = $('#try'), which = 'daily', timer, turn = 0;
  function preview() {
    var data = new URLSearchParams(new FormData(form));
    data.set('try', which);
    var mine = ++turn;
    box.classList.add('busy');
    fetch('/news/settings/try', { method: 'POST', body: data }).then(function (r) { return r.text(); }).then(function (html) {
      if (mine !== turn) return; // a later change is on its way
      box.innerHTML = html;
      box.classList.remove('busy');
    }).catch(function () { box.classList.remove('busy'); });
  }
  form.addEventListener('input', function () {
    $('#changed').hidden = false;
    clearTimeout(timer);
    timer = setTimeout(preview, 200);
  });
  all('[data-try]').forEach(function (b) {
    b.addEventListener('click', function () {
      which = b.dataset.try;
      all('[data-try]').forEach(function (x) { x.setAttribute('aria-pressed', String(x === b)); });
      preview();
    });
  });
  $('#add-topic').addEventListener('click', function () {
    var t = $('#new-topic').content.cloneNode(true);
    $('#topics').appendChild(t);
    all('#topics .name').pop().focus();
  });
})();
