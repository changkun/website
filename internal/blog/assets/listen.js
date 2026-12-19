// listen: the player of a post's or an idea's audio.
//
// A page that may have audio carries a hidden Listen button with the start
// of its manifests' address (data-audio). The audio is made minutes or days
// after the page, and the page is the same for every reader, so this script
// asks for the manifest of the page's language and shows the button only
// once it exists. It asks again when the reader switches language, and
// stops what is playing.
//
// The player is a bar fixed to the bottom of the window, with one <audio>
// that loads nothing until the reader first opens it. It steps by the
// chunks the audio was made of, keeps where the reader stopped, per page
// and language, and offers to resume from there.
(function () {
  'use strict';
  var button = document.querySelector('.listen[data-audio]');
  var bar = document.getElementById('listen-bar');
  if (!button || !bar || !window.fetch) return;

  var root = document.documentElement;
  var base = button.getAttribute('data-audio');
  var dir = base.slice(0, base.lastIndexOf('/') + 1);
  function q(sel) { return bar.querySelector(sel); }
  var audio = q('.listen-audio');
  var playBtn = q('.listen-play'), prevBtn = q('.listen-prev'), nextBtn = q('.listen-next');
  var seek = q('.listen-seek'), elapsed = q('.listen-elapsed'), total = q('.listen-total');
  var speedBtn = q('.listen-speed'), closeBtn = q('.listen-close'), note = q('.listen-note');
  var resumeRow = q('.listen-resume'), resumeBtn = q('.listen-resume-at'), restartBtn = q('.listen-restart');

  var RATES = [0.75, 1, 1.25, 1.5, 2];
  // The joined audio, as speech.Handler serves it: a name beside the manifest.
  var AUDIO_NAME = /^[a-z0-9-]+\.(en|zh)\.[0-9a-f]{12}\.mp3$/;

  var lang = langOf();
  var manifests = {}; // by language: a manifest, or null for none
  var asked = 0;      // counts requests, so that a late answer for another language is dropped
  var current = null; // the manifest the audio element holds
  var key = '';       // where the position in current is kept
  var marks = [];     // the start of each chunk of current, in seconds
  var started = false; // current has played since it was loaded
  var resumeAt = 0;
  var pending = null; // a time to seek to once the audio's metadata has loaded
  var dragging = false;
  var storedAt = 0;
  var rate = 1;
  try {
    var r = parseFloat(localStorage.getItem('listen-rate'));
    if (RATES.indexOf(r) >= 0) rate = r;
  } catch (e) {}

  function langOf() { return root.getAttribute('data-lang') === 'zh' ? 'zh' : 'en'; }

  // word is one of the player's words in the page's language.
  function word(name) {
    var s = bar.querySelector('.listen-words [data-word="' + name + '"] .lang-' + lang);
    return s ? s.textContent : '';
  }

  function clock(sec) {
    sec = Math.max(0, Math.floor(sec || 0));
    var h = Math.floor(sec / 3600), m = Math.floor(sec / 60) % 60, s = sec % 60;
    var ss = (s < 10 ? '0' : '') + s;
    if (h) return h + ':' + (m < 10 ? '0' : '') + m + ':' + ss;
    return m + ':' + ss;
  }

  function valid(m) {
    return !!m && typeof m.audio === 'string' && AUDIO_NAME.test(m.audio) &&
      typeof m.duration === 'number' && isFinite(m.duration) && m.duration > 0;
  }

  // ask fetches the manifest of the page's language, and shows or hides
  // the button by it.
  function ask() {
    var want = lang, n = ++asked;
    if (manifests.hasOwnProperty(want)) { show(); return; }
    fetch(base + '.' + want + '.json', { credentials: 'omit' }).then(function (res) {
      return res.ok ? res.json() : null;
    }).then(function (m) {
      manifests[want] = valid(m) ? m : null;
    }, function () {
      // Unknown, so asked again at the next switch.
    }).then(function () {
      if (n === asked && want === lang) show();
    });
  }

  function show() {
    var m = manifests[lang];
    if (!m) { button.hidden = true; return; }
    button.querySelector('.listen-minutes').textContent = Math.max(1, Math.round(m.duration / 60));
    button.hidden = false;
  }

  // now is where the player is: a seek waiting for the audio's metadata,
  // or the audio's own time.
  function now() { return pending !== null ? pending : audio.currentTime || 0; }

  function duration() {
    if (isFinite(audio.duration) && audio.duration > 0) return audio.duration;
    return current ? current.duration : 0;
  }

  // load puts manifest m into the audio element. With preload none, the
  // audio itself is fetched only when it plays.
  function load(m) {
    current = m;
    key = 'listen:' + base + '.' + lang;
    started = false;
    pending = null;
    marks = (m.chunks || []).map(function (c) { return Number(c && c.start); })
      .filter(function (t) { return isFinite(t) && t >= 0; })
      .sort(function (a, b) { return a - b; });
    audio.src = dir + m.audio;
    audio.defaultPlaybackRate = audio.playbackRate = rate;
    seek.max = m.duration;
    total.textContent = clock(m.duration);
    render();
  }

  // stored is where the reader stopped in current, or 0.
  function stored() {
    try {
      var v = JSON.parse(localStorage.getItem(key) || 'null');
      if (v && v.audio === current.audio && typeof v.at === 'number' && v.at < current.duration - 10) return v.at;
    } catch (e) {}
    return 0;
  }

  // store keeps where the reader is, at most every few seconds unless
  // forced; near either end it forgets it.
  function store(force) {
    if (!current || !started) return;
    var t = Date.now();
    if (!force && t - storedAt < 4000) return;
    storedAt = t;
    var at = now();
    try {
      if (at < 10 || duration() - at < 10) localStorage.removeItem(key);
      else localStorage.setItem(key, JSON.stringify({ audio: current.audio, at: Math.floor(at) }));
    } catch (e) {}
  }

  function labels() {
    var named = [[prevBtn, 'prev'], [nextBtn, 'next'], [closeBtn, 'close']];
    for (var i = 0; i < named.length; i++) {
      named[i][0].setAttribute('aria-label', word(named[i][1]));
      named[i][0].title = word(named[i][1]);
    }
    seek.setAttribute('aria-label', word('seek'));
    var r = rate + '\u00d7';
    speedBtn.textContent = r;
    speedBtn.setAttribute('aria-label', word('speed') + ' ' + r);
    speedBtn.title = word('speed');
    note.title = current && current.voice ? word('ai') + ': ' + current.voice : word('ai');
  }

  function render() {
    var playing = !audio.paused && !audio.ended;
    bar.classList.toggle('is-playing', playing);
    var w = word(playing ? 'pause' : 'play');
    playBtn.setAttribute('aria-label', w);
    playBtn.title = w;
    var t = now(), d = duration();
    if (!dragging) {
      seek.value = t;
      elapsed.textContent = clock(t);
      seek.style.setProperty('--fill', (d ? Math.min(100, t / d * 100) : 0) + '%');
    }
    seek.setAttribute('aria-valuetext', clock(dragging ? +seek.value : t) + ' / ' + clock(d));
    nextBtn.setAttribute('aria-disabled', chunkOf(t) + 1 < marks.length ? 'false' : 'true');
  }

  function position() {
    var ms = navigator.mediaSession;
    if (!ms) return;
    try { ms.playbackState = audio.paused ? 'paused' : 'playing'; } catch (e) {}
    var d = duration();
    if (!d || !ms.setPositionState) return;
    try {
      ms.setPositionState({ duration: d, playbackRate: audio.playbackRate || 1, position: Math.min(now(), d) });
    } catch (e) {}
  }

  // session tells the system what plays, so a locked phone shows it with
  // its controls.
  var sessionSet = false;
  function session() {
    var ms = navigator.mediaSession;
    if (!ms) return;
    try {
      var h = document.querySelector('.article-title');
      var title = h ? (h.querySelector('.lang-' + lang) || h).textContent.trim() : document.title;
      ms.metadata = new window.MediaMetadata({
        title: title,
        artist: 'Changkun Ou',
        album: "Changkun's Blog",
        artwork: [{ src: 'https://changkun.de/logo.png', type: 'image/png' }]
      });
    } catch (e) {}
    if (sessionSet) return;
    sessionSet = true;
    var handlers = {
      play: play,
      pause: function () { audio.pause(); },
      stop: close,
      seekbackward: function (d) { seekTo(now() - (d && d.seekOffset || 10)); },
      seekforward: function (d) { seekTo(now() + (d && d.seekOffset || 10)); },
      seekto: function (d) { if (d && typeof d.seekTime === 'number') seekTo(d.seekTime); },
      previoustrack: prev,
      nexttrack: next
    };
    for (var name in handlers) {
      try { ms.setActionHandler(name, handlers[name]); } catch (e) {}
    }
  }

  // seekTo moves to time t. Before the audio's metadata has loaded, the
  // time waits in pending, since not every browser keeps a time set then.
  function seekTo(t) {
    hideOffer();
    t = Math.max(0, Math.min(t, duration() - 0.1));
    if (audio.readyState < 1) pending = t;
    try { audio.currentTime = t; } catch (e) {}
    render();
    position();
  }

  // chunkOf is the index of the chunk that time t is in, or -1. A seek can
  // land a little before a mark, which still counts as the mark.
  function chunkOf(t) {
    var i = -1;
    for (var k = 0; k < marks.length && marks[k] <= t + 0.25; k++) i = k;
    return i;
  }

  // prev goes to the start of the chunk being read, or, within its first
  // two seconds, to the start of the one before.
  function prev() {
    var t = now(), i = chunkOf(t);
    if (i > 0 && t - marks[i] < 2) i--;
    seekTo(i >= 0 ? marks[i] : 0);
  }

  function next() {
    var i = chunkOf(now());
    if (i + 1 < marks.length) seekTo(marks[i + 1]);
  }

  // play plays from where the player is; while the resume offer shows, it
  // resumes, so the largest control never loses the reader's place.
  function play() {
    if (!resumeRow.hidden) seekTo(resumeAt);
    var p = audio.play();
    if (p && p.catch) p.catch(function () { render(); });
  }

  function offer(at) {
    resumeAt = at;
    q('.listen-resume-time').textContent = clock(at);
    resumeRow.hidden = false;
  }

  function hideOffer() {
    if (resumeRow.hidden) return;
    var focused = resumeRow.contains(document.activeElement);
    resumeRow.hidden = true;
    if (focused) playBtn.focus({ preventScroll: true });
  }

  // fit gives the page room below for the bar, so it never covers the end
  // of the page.
  function fit() {
    if (!bar.hidden) root.style.setProperty('--listen-h', bar.offsetHeight + 'px');
  }

  function reveal() {
    bar.hidden = false;
    // The elapsed time takes the room the total needs, so the bar keeps still.
    elapsed.style.minWidth = Math.ceil(total.getBoundingClientRect().width) + 'px';
    root.classList.add('listening');
    button.setAttribute('aria-expanded', 'true');
    labels();
    fit();
  }

  function open() {
    var m = manifests[lang];
    if (!m) return;
    if (current !== m) load(m);
    reveal();
    session();
    var at = started ? 0 : stored();
    if (at) {
      offer(at);
      render();
      resumeBtn.focus({ preventScroll: true });
    } else {
      play();
      playBtn.focus({ preventScroll: true });
    }
    fit();
  }

  function close() {
    store(true);
    audio.pause();
    hideOffer();
    bar.hidden = true;
    root.classList.remove('listening');
    root.style.removeProperty('--listen-h');
    button.setAttribute('aria-expanded', 'false');
    if (navigator.mediaSession) {
      try { navigator.mediaSession.playbackState = 'none'; } catch (e) {}
    }
    if (bar.contains(document.activeElement)) button.focus({ preventScroll: true });
  }

  button.addEventListener('click', function () {
    if (bar.hidden) open();
    else playBtn.focus({ preventScroll: true });
  });
  playBtn.addEventListener('click', function () {
    if (audio.paused || audio.ended) play();
    else audio.pause();
  });
  prevBtn.addEventListener('click', prev);
  nextBtn.addEventListener('click', next);
  closeBtn.addEventListener('click', close);
  resumeBtn.addEventListener('click', function () { seekTo(resumeAt); play(); });
  restartBtn.addEventListener('click', function () { seekTo(0); play(); });
  speedBtn.addEventListener('click', function () {
    rate = RATES[(RATES.indexOf(rate) + 1) % RATES.length];
    audio.defaultPlaybackRate = audio.playbackRate = rate;
    try { localStorage.setItem('listen-rate', String(rate)); } catch (e) {}
    labels();
  });

  // The seek bar shows the time it points at while dragged, and seeks when
  // let go. Arrow keys step five seconds, page keys thirty.
  seek.addEventListener('input', function () {
    dragging = true;
    var d = duration(), t = +seek.value;
    elapsed.textContent = clock(t);
    seek.style.setProperty('--fill', (d ? t / d * 100 : 0) + '%');
    render();
  });
  seek.addEventListener('change', function () {
    dragging = false;
    seekTo(+seek.value);
  });
  seek.addEventListener('keydown', function (e) {
    var step = { ArrowLeft: -5, ArrowDown: -5, ArrowRight: 5, ArrowUp: 5, PageDown: -30, PageUp: 30 }[e.key];
    if (!step) return;
    e.preventDefault();
    seekTo(now() + step);
  });

  ['play', 'pause', 'timeupdate', 'ratechange', 'loadedmetadata', 'durationchange', 'ended', 'emptied', 'seeked'].forEach(function (name) {
    audio.addEventListener(name, render);
  });
  ['play', 'pause', 'ratechange', 'loadedmetadata', 'seeked'].forEach(function (name) {
    audio.addEventListener(name, position);
  });
  audio.addEventListener('loadedmetadata', function () {
    if (pending === null) return;
    var t = pending;
    pending = null;
    if (Math.abs(audio.currentTime - t) > 0.5) audio.currentTime = t;
  });
  audio.addEventListener('emptied', function () { pending = null; });
  // A lock screen or a media key can play the audio while the bar is
  // closed; the bar comes back with it.
  audio.addEventListener('play', function () { if (bar.hidden && current) reveal(); });
  audio.addEventListener('playing', function () { started = true; });
  audio.addEventListener('timeupdate', function () { store(false); });
  audio.addEventListener('pause', function () { store(true); });
  window.addEventListener('pagehide', function () { store(true); });
  if (window.ResizeObserver) new ResizeObserver(fit).observe(bar);

  // The language switch sets data-lang on the page: stop what plays, let
  // go of its audio, and ask for the manifest of the other language.
  new MutationObserver(function () {
    var l = langOf();
    if (l === lang) return;
    if (!bar.hidden) close();
    if (current) {
      store(true);
      current = null;
      started = false;
      audio.removeAttribute('src');
      audio.load();
    }
    lang = l;
    button.hidden = true;
    ask();
  }).observe(root, { attributes: true, attributeFilter: ['data-lang'] });

  ask();
})();
