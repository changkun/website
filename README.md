# changkun.de

One Go binary serves changkun.de:

- `/` serves the static site embedded from `static/`. The home page
  (`static/index.html`) links every book of the books page
  (`static/books/index.html`) under the same name and in the same order; a
  test fails when a book is on one page and not on the other. The books
  page stands the books face-out on shelves, one shelf to a theme, each
  book with its cover; see [Covers](#covers). A button switches it between
  English and Chinese; see [Books in two languages](#books-in-two-languages).
  A button under each book saves it on the reader's device; see
  [Books without a connection](#books-without-a-connection).
- `/<folder>/` serves each folder of `WWW_DIR`, such as the books and the
  blog. See [Folders](#folders).
- `/library/` is Changkun's Zotero library, browsable by the owner and
  shareable by topic. See [Library](#library).
- `/news/` is the owner's own front page, which anyone can read: a daily and a
  weekly list from the sources they choose. See [News](#news).
- `/blog/audio/` serves the blog's posts and ideas read aloud. See
  [Speech](#speech).

It also serves golang.design, from a folder. See [Sites](#sites).

## Usage

```
$ docker network create traefik_proxy
$ make build && make up
```

`make build` runs the tests, builds a Linux binary, and builds the image.

The site needs no configuration. Without the publishing credentials, the
blog's editor previews but does not publish; without the Zotero credentials,
`/library/` answers 503; without anyone allowed to log in, `/news/` answers
503; without `OPENAI_API_KEY`, no new audio of the blog is made.

## Layout

| Path | Contents |
|---|---|
| `main.go` | Signal handling, the HTTP server, request logging |
| `site.go` | The embedded `static/` site and its file server |
| `www.go` | The folders of `WWW_DIR` and the sites of `WWW_SITES` |
| `internal/offline/` | What a reader saves of each book, listed and served |
| `internal/ideas/` | Commits to the blog repository, and the pipeline that writes up an idea |
| `internal/ideas/prompts/` | Model prompts, as Go text templates embedded in the binary |
| `internal/research/` | The research page, rendered from a checkout of changkun/research |
| `internal/blog/` | The blog, rendered from a checkout of changkun/blog, and its editor |
| `internal/speech/` | The blog read aloud: the text that is read, its chunks, the voice, the MP3 files, the worker |
| `speak.go` | Starts the speech worker, and the `speak` command that runs it once |
| `internal/library/` | The library: Zotero sync, owner pages, shares, comments |
| `internal/news/` | The owner's news: sources, ratings, the daily and weekly lists, their pages |
| `internal/news/prompts/` | Model prompts for rating and for the summaries |
| `internal/owner/` | The owner's login and session, for the library, the news and the editor |
| `internal/githubtest/` | GitHub's API served from a bare repository on disk, for tests |
| `tools/covers/` | Renders the cover images of the books page (Node, not part of the binary) |

## Covers

Each book on the books page stands on its theme's shelf as its cover, a
WebP in `static/books/covers/`, 450 pixels wide, and the cover of its Chinese
edition in `static/books/covers/zh/`. `make covers` writes them all (or `node covers.mjs
<name>...` in `tools/covers/` for some): a book whose site shows a cover is
photographed from the landing page of each language, so the image is what a reader
finds after the click, and a book without one gets the cover drawn for it in
`tools/covers/drawn.html`. The script then sets each `<img>` on the page to
the file's size and to a `?v=` of its content, since browsers keep an image
at an unchanged address for hours. A test fails when a book on the page has
no cover.

It needs Node and a headless Chromium: set `CHROMIUM` to a binary on disk,
or run `npx playwright-core install chromium-headless-shell` in
`tools/covers/` once. Run it again when a book changes its cover. A book
that joins the page goes into one of the themes (a `<section class="theme">`
on the page, and into the homepage's Books group at the same place in the
order), into the list in `covers.mjs`, and into `internal/offline/books.go`. The homepage's CSS holds how many
rows its books take in two and in three columns; a test names the right
numbers when they are off.

## Books in two languages

The books page is written in English, and each element carries its Chinese in
`data-zh`; `data-zh-href`, `data-zh-src`, and `data-zh-height` hold a book's
Chinese edition and cover. The page opens in the language of `?lang=en` or
`?lang=zh`, else the last choice made here or on the blog (both keep it in
`localStorage` as `lang`), else the first of the browser's languages that is
English or Chinese, else English. WeChat's browser gets Chinese. English links
name the English edition explicitly, since some books' bare addresses open the
Chinese one. A test fails when a book has no Chinese title, edition, or cover.

## Books without a connection

A button on the books page saves one edition of a book in the browser. The
book then opens at its usual address without a connection, with its figures,
films drawn on the page, recordings and search. A reader who is connected
still reads the book as it is published, and one who saves nothing gets no
service worker.

The homepage and the books page are saved with the first book and go with the
last, so `changkun.de` and `changkun.de/books` open without a connection too
and lead to it. A link to a book that names the edition which is not saved, or
none, opens the one that is. On a device that is offline, any other address of
the site shows a page that lists the saved books. While the device is on a
network, the worker leaves the rest of the site alone.

| Part | What it does |
|---|---|
| `internal/offline/` | Lists the files of each edition, each with a hash of its content, at `/books/offline/`, and serves them by hash |
| `static/books/offline.js` | The buttons. Fetches the files of a copy, checks each against its hash, and records the copy when all are in |
| `static/offline-sw.js` | The service worker, registered for each saved book's folder, for `/books/`, and for `/`. Asks the network first, and answers from the copy when the network or the server fails, or brings nothing for five seconds |

When a book is published again, nothing needs to be done: the server sees the
new files, and the books page brings a reader's copy up to date the next time
it opens with a connection, fetching the files that changed. Until all of
them are in, the old copy stays.

A copy leaves out what a page only offers to download: PDFs, EPUBs, archives,
and the films as videos. `internal/offline/books.go` names each edition, where
it opens, and what in the book's folder belongs to another edition only. A
book that joins the books page needs its editions there; a test fails without
them. After a change to `offline.js`, set the `?v=` in the page to what the
test asks for.

The files are served with `no-transform`, since Cloudflare otherwise rewrites
e-mail addresses in pages, and their hashes would not match.

Safari may delete what a site stored after seven days of use without a visit
to it, so the page tells a reader there to add it to the home screen, where
this does not apply; `static/books/manifest.json` makes it an app there, with
copies of its own.

To take the feature back, remove the script from the page and serve an
`offline-sw.js` that unregisters itself: browsers fetch the worker again when
a reader opens a saved book, or any page of the site, with a connection.

## Folders

A folder of `WWW_DIR` is served at `/<folder>/` from the moment it exists, so
publishing one takes an `rsync` or a `git clone` into `WWW_DIR`, and no
restart. In production `WWW_DIR` is `/www/changkun.de`, mounted read-only.

Folders are served like files on disk: a folder without an `index.html` is
listed, and symlinks are followed. Hidden files, such as `.git`, are not
served. A name the embedded site has, such as `books`, stays the site's.

File responses have no write timeout, since some are 80 MB.

`research` is a checkout of
[changkun/research](https://github.com/changkun/research), so a `git pull`
there publishes a paper or a change to the page. The website renders
`/research/` from the checkout's `README.md`, again whenever it changes, and
serves the page's stylesheet and portrait from the binary. A talk at
`/research/talks/<name>.pdf`, where `/talk/<name>.pdf` redirects, is found in
the dated folder that holds it. Without a `README.md` the folder is served like
any other.

`blog` is a checkout of [changkun/blog](https://github.com/changkun/blog),
which holds the posts and ideas as markdown in its `content` folder. The
website renders every page, list, tag, feed and the sitemap from it, and
builds them again within seconds of the checkout changing, so a `git pull`
there publishes a post. The addresses are those Hugo, which built the blog
before, gave the pages, and `internal/blog/testdata/live.txt` lists them;
`BLOG_CHECKOUT=<checkout> go test ./internal/blog` checks a checkout against
it. Math between `$` or `$$` reaches MathJax as written. HTML in the
markdown is written into the page as it is, except in the deep dive of an
idea, which a model writes: there HTML shows as text, a link or an image
whose address could run script (`javascript:` and the like) points nowhere,
and a heading keeps only its anchor. Without a `content` folder, the folder
is served like any other.

`/blog/new` is the blog's editor, for the owner only: a post or an idea in
markdown, with files attached by button, drop or paste, up to 25 MB each,
and a preview the website renders as it will the page. Each file goes to
the blog repository as a blob when attached, so a draft, kept in the
browser, keeps its files. Publishing a post commits it with its files in
one commit, through GitHub's Git Data API, to
`content/posts/<date>-<name>.md`, or to a folder of that name when it has
files; it never replaces a page, and refuses an address a page or an alias
has. An idea goes through the [ideas pipeline](#ideas), and into a folder
when it has files. A video or a sound in image syntax, `![](clip.mp4)`, plays in
the page, and a file beside a page is linked by its full address, so it
also shows in lists and feeds. An image alone in its paragraph with a title,
`![alt](fig.png "caption")`, is a figure with the title as its caption. A
figure whose image is a drawing of the folder, `fig-N.<lang>.svg`, has the
drawing written into the page itself, so that its text is set in the
page's font: cleaned again by the ideas pipeline's whitelist, with a
prefix before its ids so that no two drawings on a page share one, and
without its font family. Lists, feeds, and a drawing the whitelist refuses
keep the image. A drawing with `fig-N.motion.json` beside it is a
[figure that moves](#figures-that-move), played on the page by
`motion.js`. A click or tap on any image or drawing in a post opens it over
the page, to pinch, pan and zoom; a drawing opens as a copy of itself. Without `GIT_TOKEN` and `LLM_API_KEY` the
editor previews but does not publish.

The owner also sees an Edit link on each post and idea, served to no one
else, which opens it in the editor at `/blog/edit/<address>`, with its
title, front matter, text and files. Saving commits the file over itself,
with the files added and without those taken off, in one commit named
`posts: <title>`, or `ideas: <title>`. The date and the address stay,
`lastmod` is set, and the rest of the front matter stays as written; a post
of one file that gains files moves into a folder of its name. If the file
changed in the repository since the editor opened it, saving is refused
rather than undo that change.

### Listening

Posts and ideas dated 2026 or later can be listened to. Once a page's audio
exists in the reader's language, a Listen button with the audio's length
shows beside the page's date; until then the page shows no button. The
audio is made after the page is published, and the page itself never
changes for it: its script asks for the audio's manifest on each visit.
The button opens a bar at the bottom of the window, with play and pause, a
step back or forward by section, a seek bar with the time, speeds from 0.75
to 2, and a close button. The bar says that the voice is AI-generated. A
phone shows the page's title and the controls on its lock screen. The
player keeps where the reader stopped, for each page and language, and
offers to resume there. Switching the language stops the audio and shows
the button for the other language if that audio exists. The audio is
served at `/blog/audio/` from `AUDIO_DIR`, as described in
`internal/speech`.

## Sites

A site that `WWW_SITES` lists is served from a folder of its own, under the
rules of the folders above: every path of the host, and of its `www.` name,
comes from the folder, and none of changkun.de's pages or APIs answer for it.
In production golang.design is `/www/golang.design`, mounted read-only, which
its repositories publish to. A missing file is a plain 404, which traefik
replaces with the folder's `404.html`.

## Ideas

An idea published from the editor is written up in the background: the
pipeline fetches the linked pages, generates a title if none is given,
polishes the idea and translates it, picks a slug, writes a sourced deep
dive, adds [figures](#figures) to it, translates it, and commits the post to
`content/ideas/`. If the title or the translation fails, nothing is
published. A `{{%` or `{{<` in the deep dive or its translation is broken
into `{ {%` or `{ {<`, so that it cannot end the deep dive's block.
`changkun.de/ideas/` redirects to the blog's idea pages.

### Models

Model calls go through [Lux](https://github.com/latere-ai/lux), the model
gateway of the [latere platform](https://platform.latere.ai), in its native
dialect (`POST $LLM_BASE_URL/lux/v1/generate`). Hence:

- `LLM_BASE_URL` is the gateway root, not a provider-compatible path such as
  `.../anthropic`.
- Model names must match the gateway's catalog exactly. Lux does no aliasing.
- `LLM_API_KEY` is a Lux Key created on the platform. Scope it to the two
  models and give it a budget.

`LLM_MODEL` writes the deep dive, using web search and fetch so that citations
point at real pages, and plans, draws and checks its figures.
`LLM_TITLE_MODEL` does everything else: titles, slugs, polishing, and
translation, the figures' texts included.

### Figures

After the deep dive is written, `LLM_MODEL` plans zero to three figures for
it, most often none. A figure is one of four kinds:

- A scene, drawn by the model as SVG: a real object or place in which the
  idea can be seen at work, with a background, one light direction, shadows
  and its subject's own colors. The plan considers it before a diagram. A
  measured number written in a scene is checked as a chart's is.
- A diagram, drawn by the model as SVG: a concept, a flow, a construction,
  the plot of a function, or a chart. A chart shows only numbers written in
  the idea, its linked pages or the deep dive, and names its source; the
  pipeline drops a chart with a number or a source it cannot find there.
- A figure that moves, for a process step by step, a dynamic or random
  process, an algorithm, a construction, or a quantity the reader varies:
  a diagram, its first frame, and keyframes in `fig-1.motion.json`
  ([below](#figures-that-move)).
- A photo, made by OpenAI's Image API (`gpt-image-2.6-flare`, 1536×1024,
  medium quality, WebP), with no text in it and a caption that says it is
  generated. Without `OPENAI_API_KEY` the plan offers no photos.

Each drawing is parsed as XML and rewritten from a whitelist of SVG elements
and attributes: shapes, text, gradients, markers, clip paths and masks.
Scripts, `foreignObject`, event handlers, animation, links, images, and any
`url()` or `href` that points outside the drawing refuse the whole drawing;
`<style>`, `<use>`, filters, classes and other unknown parts are dropped.
The root needs a viewBox, and a drawing is at most 256 KB. If `resvg` or
`rsvg-convert` is on PATH, as in the image, the drawing is rendered to PNG
and shown to the model once, which corrects overlapping, clipped or small
text and anything that does not match the caption; the correction goes
through the same check.

A drawing is committed as `fig-1.en.svg` and `fig-1.zh.svg`, the second with
its labels translated; a photo as `fig-1.webp` for both languages. Each goes
in after the paragraph the plan names, with its caption as the image's title.
On the dark theme the drawings are inverted, except scenes: the pipeline
marks the root of a scene `data-scene="true"`, keeps its background, and the
page shows it as it is on both themes.

`LLM_TITLE_MODEL` translates the captions, descriptions and labels in one
call, given each figure's brief: a label is the text of one `<text>`
element, sent with its lines together and given back line by line, so the
same words in two places can be translated apart. Texts that come back
missing are asked for once more; a figure whose texts are still incomplete
is dropped, and the others publish. Each translated drawing is then
rendered and shown to `LLM_MODEL`, which may change the text and line
breaks of labels that overflow, stay untranslated or miss the sense, and
nothing else. Any failure drops the figure, or all of them, logs why, and
publishes the idea without.

#### Figures that move

A figure that moves is drawn, checked and reviewed as a diagram, with an id
on each element that changes. `LLM_MODEL` then writes its keyframes as JSON,
never code, one file for both languages:

```json
{"control": "play", "duration": 0.8, "hold": 1.5, "frames": [
  {"label": {"en": "Start", "zh": "..."}, "set": {}},
  {"label": {"en": "It moves", "zh": "..."}, "set": {"walker": {"transform": "translate(120 0)"}}},
  {"label": {"en": "Next edge", "zh": "..."}, "set": {"pick": {"x1": "40", "x2": "130"}}, "jump": ["pick"]}
]}
```

`control` is `play`, a loop with play, pause and step buttons, or `slider`,
with `"slider": {"label", "min", "max", "step", "unit"}` and each frame's
place on it in `at`. A frame sets attributes of elements by id; what it
leaves out keeps the last value an earlier frame gave it, or the drawing's.
`jump` lists elements the frame sets that go to their new place at once
instead of moving there, such as a highlight that moves to another edge;
they jump as a played move begins, with the step label, or halfway between
two frames on a slider. The attributes allowed are transform, x, y, cx, cy, x1 to y2, r, rx, ry,
width, height, points, d (keeping its commands), the opacities, fill,
stroke, stroke-width, stroke-dasharray, stroke-dashoffset and visibility.
The pipeline refuses keyframes with an id the drawing lacks or has twice,
another attribute, a value the drawing's own check refuses or that does not
fit its attribute, a number that is not finite or above 10⁶, more than 24
frames or 40 elements, or more than 64 KB. It applies each frame to the
drawing, renders up to six of them, and shows them to the model with the
keyframes and any problems found, for one correction. Without a renderer,
or when the keyframes still fail, the figure publishes still. The step and
slider labels are translated with the other texts.

On an idea's page, where the drawing is written into the page with a
prefix before its ids, `motion.js` fetches the keyframes, checks them
again, and plays them on that drawing with the controls of `ifig.js`. Numbers move between frames when both values have the same
form, hex colours blend, anything else switches halfway, and what a frame
lists in `jump` takes its new value at once. It plays only
on screen, starts paused for readers who ask for reduced motion, and on any
failure leaves the drawing still, as readers without script see it; feeds
and lists show the image.

To try the step on an idea already published, without committing anything:

```
website figures -idea content/ideas/<file>.md -out /tmp/figures
```

It needs `LLM_API_KEY`, and `OPENAI_API_KEY` for photos, and writes the
markdown it would commit as `index.md`, the figure files, and each drawing as
first drawn, and the keyframes as first written, before their check, under
`drafts/`. `-lang zh` names the deep
dive's source language when it was written in Chinese. The pipeline places
figures before the deep dive is translated; here the translation exists, so
a figure goes in after as many paragraphs as in the source, or at the end if
the two do not have as many. On the server, after `make build && make up`:

```
docker exec website /app/website figures \
  -idea /www/changkun.de/blog/content/ideas/<file>.md -out /data/figures-try
```

## Speech

Every post and idea dated 2026-01-01 or later that is not a draft gets an
audio version in English and in Chinese. Older pages get none.

What is read is the title, then the headings, paragraphs, list items and
quotes, in order. Code, tables, images with their captions, videos,
display math, footnotes and bare web addresses are left out. A link is read
as its text, and inline math as words, such as `x^2` as "x squared"; math
the converter cannot read is left out. A parenthesis that only cites a
source, such as `([Author, Title](url))` or `(Lean: name)`, is left out too.
An idea's deep dive is read after the idea, with its disclaimer;
`speech.ReadDeepDive` switches that off.

The text is cut into chunks at paragraph ends, each 45 to 90 seconds of
speech: about 600 to 1,150 English characters, or 260 to 520 Chinese. The
title and each heading are chunks of their own. OpenAI's
`gpt-realtime-2.1-mini` speaks each chunk in the voice `marin`, through the
Realtime API, in one session per page and language. (OpenAI ends its speech
models tts-1, tts-1-hd and gpt-4o-mini-tts on 2027-01-06.) The model also
returns a transcript of what it said. If the transcript leaves out more
than 5% of the chunk's letters, or adds more than 25% (a symbol read out in
words, such as "≥" as "at least", adds a few; a voice that runs on adds a
whole chunk), the chunk is asked for again in a new session, three tries in
all. If it still differs, that page gets no new
audio in that language, and the server logs why. `lame` encodes each chunk
as one clip: MP3 at a constant 48 kbps, mono, 24 kHz, which keeps a voice
clear at 21 MB an hour. The clips are then joined, with short pauses
between them, into one file per page and language.

The files are in `AUDIO_DIR`, `/data/audio` by default, served at
`/blog/audio/`:

| File | Contents |
|---|---|
| `clips/<id>.mp3` | One chunk. The id is a hash of its text, language and voice, so a clip is never rewritten |
| `<key>.<lang>.<sum>.mp3` | A page's audio in one language. `<key>` is the page's address with `--` for `/`, such as `posts--x`; `<sum>` changes when the audio does |
| `<key>.<lang>.json` | The manifest: the audio's file name, its length, and where each chunk begins |
| `budget.json` | How many characters were sent to the voice today. Not served |

The server makes the audio itself when `OPENAI_API_KEY` is set, `WWW_DIR`
holds the blog's checkout, and `lame` is installed, as it is in the image.
Within a minute of a change to the checkout it makes what is missing, one
page and language at a time, newest page first, and encodes at the lowest
CPU priority so that the site goes first. After an edit, only the chunks
whose text changed are spoken again, usually one or two; the rest keep
their clips, and the page's audio is joined again. The audio before the
edit stays, for readers who still have the old manifest; older versions
are deleted. A page that fails, or a pass that cannot reach the voice, is
tried again an hour later.

The server sends at most 400,000 characters a day to the voice
(`speech.DailyBudget`). At the published prices that is about $13 of
English or $26 of Chinese, 8.5 or 19 hours of speech. A page that does not
fit in what is left of the day waits for the next one.

To make audio from a checkout on another machine:

```
$ go run . speak -blog ~/dev/changkun.de/blog -out ./data/audio [-only /posts/x/] [-dry] [-fake]
```

`-dry` calls nothing and writes nothing. It prints, for each page and
language, the chunks whose clips are not yet in the `-out` folder, with
their characters, minutes and an estimated cost and the prices it
assumes, and then the totals. Run against the server's audio folder, it
shows what the worker will still buy. `-fake` speaks with a stand-in
voice, tones as long as the text would take to read, so that the player
can be tried without a key. Without either flag the command needs
`OPENAI_API_KEY` and `lame`, and the daily limit does not apply, so run
`-dry` first. On 2026-12-19 the 79 pages of 2026 came to 1,070,000
characters in the two languages: 29 hours of speech, an estimated $43. Three quarters of the
ideas' text is their deep dives.

## Library

`/library/` serves the Zotero library. Zotero is the only source of entries
and topics (collections); the server keeps a cache it can rebuild at any time
and owns only shares and the comments on them. The design, with its reasoning,
is in [the design doc](https://claude.ai/artifact/4jUmk2S2wv4XXSe6fsWab2).

### Run it locally

With the 1Password CLI signed in:

```
$ make run
```

This serves the site at <http://localhost:8080>, syncs your library into `./data`, and serves it at
<http://localhost:8080/library/>. Without `op`, the site runs and `/library/`
answers 503. `LIBRARY_DEV_OWNER=1` makes requests from
this machine the owner, so no login is needed; it has no effect behind a
proxy. Share links work locally too: open one in a private window.

### Data

```
$LIBRARY_DIR/
  cache.json        Zotero items and collections; rebuilt by sync, safe to delete
  state/            the only data that exists nowhere else; back it up
    shares.yaml     every share: title, topics, members, tokens
    <id>.jsonl      one per share: comments, suggestions, hides; append-only
    read.txt        ids of inbox items marked read
    session.key     signs the owner's session cookie, for the editor too
```

Sync runs at start, every `SYNC_INTERVAL`, and on Sync now. It fetches only
what changed since the cached library version (Zotero Web API v3, read-only
key). On any error the site keeps serving the last good copy, the owner pages
show the error, and `/library/healthz` answers 503 once the last good sync is
an hour old.

### Routes

| Route | Who | Returns |
|---|---|---|
| `GET /library/` | owner | Topic tree and all entries |
| `GET /library/` | anyone else | Every public share's topics together, read-only, without comments; an empty library if none is public |
| `GET /library/t/<key>` | owner | One topic, with its subtopics' entries |
| `GET /library/e/<key>` | owner | One entry, with comments from every share |
| `GET /library/e/<key>` | anyone else | One entry of a public share, without comments; else the login page |
| `GET /library/inbox` | owner | Every comment and suggestion, unread in bold |
| `GET /library/shares` | owner | Every share, its links, revoke |
| `POST /library/sync` | owner | Sync now |
| `GET /library/s/<token>` | member | The share: entries, suggestions, comments |
| `GET /library/s/<token>/e/<key>` | member | One entry with the share's comments |
| `GET /library/p/<id>` | anyone | A public share, read-only, without comments |
| `GET /library/healthz` | anyone | 200, or 503 when sync is stale |

Every list accepts `?q=` (every word must match title, authors, venue, or
year), `?sort=` (`year`, `title`, `authors`, `venue`, `added`; `-` in front
for descending; default `-year`) and `?page=`. Share pages also accept `?t=`,
a topic inside the share. On a wide screen a list page has three panes:
topics, entries, and the selected entry with its comments; `?e=<key>` selects
an entry, and an entry's page with `?pane=1` returns only that pane. Adding
`.bib` to a list's path (`/library/all.bib` for the whole library) returns
the same entries as BibTeX.

### Login

One login, at `/login`, serves the whole site: the library's owner pages,
the blog's editor and the Edit link on posts. The page runs the browser PKCE
flow with `/login-sdk.js`, so `https://changkun.de/login` must be on the
`changkun-blog` client's redirect URIs. The token is checked against
`AUTH_ALLOWED_PRINCIPALS` and `AUTH_ALLOWED_CLIENTS` once, and the server then
sets its own cookie for the whole site for 30 days, and a `signed_in` cookie
that pages' scripts may read. A page that needs the owner sends a visitor to
`/login?next=<page>`, which goes back after; `next` may be the home page or a
page of the library, the blog or the news. `POST /logout` ends the session, and the
login page it goes on to logs out of latere too, so pages that read the latere
token, such as urlstat's dashboard, are logged out with it. The home page's
footer links to the login page, and shows Logout when `signed_in` is set.

## News

`/news/` is the owner's front page. It reads the sources they
choose by date or by author, never by a site's own ranking, rates each item
against topics written in their own words, and makes two lists that end: one
a day and one a week, each with a summary to skim. Everything is set on the
page; nothing needs a deploy.

A list has its items by topic, in the order that the topics have in Settings,
with the best item of each first. The last section is
[Discovery](#discovery), with what is outside the topics. The topics stay
beside the list on a wide screen and above it on a narrow one, to go from one
to another.

### Who sees what

Anyone can read the lists, today's and the past ones, without a login. They see
the names of the topics, but not the words or the weights behind them. Search
engines are asked not to list the pages. Logged in, the owner also sees the
items of private sources, why each item is there, what was left out, what they
saved, the sources and the settings, and only they can change anything.

A source is made private with the box beside it on Sources, or with
`private: true` in `config.yaml`. That takes effect at once, on past lists too.
What visitors get is then without:

- every item that a private source has, even if a public source has it as well;
- the summary of a list with such an item, because it was written from all of
  the list's items;
- the items of a source that was removed, because nothing says any more whether
  it was private.

### Add a source

Paste anything into the box on Sources, one per line. The server finds out how
to read it and shows what it has now, before it is added:

| Paste | Read through |
|---|---|
| A site or a feed's address | The feed it announces or links to, else a feed at a usual place, else the page itself, watched for new links |
| A YouTube channel or one of its videos | The channel's feed |
| A Bilibili, Weibo, 小宇宙 or Zhihu page, and other sites without feeds | [RSSHub](https://docs.rsshub.app), over 1,000 sites |
| The name of a WeChat account, or one of its articles | wechat2rss's public list of accounts |
| A podcast's name or its Apple Podcasts page | The podcast's feed |
| `@name@mastodon.social` | The account's feed |
| `cs.HC`, or words | arXiv; Hacker News stories and arXiv papers with these words |

A page that a site fills by its own choice, such as Bilibili's front page, a
hot list or a trending page, is refused, and the page says why. A few sites,
such as Zhihu, answer RSSHub only with a login: put it in `.env.rsshub`, for
example `ZHIHU_COOKIES=...`, and run `docker compose up -d rsshub`.
Reddit and 抖音 refuse the server, with or without RSSHub.

RSSHub opens a browser for many of its sites, so the server sends it two
requests at a time, and `docker-compose.yml` limits its memory to 900 MB. Seven
sites looked up at once took half a minute.

### How an item is ranked

```
score = 100 x (weighted mean of relevance, depth, trust, crowd) x freshness x kind
```

- Relevance: how well it fits a topic, times the topic's weight. Rated by
  `LLM_TITLE_MODEL`, or matched by the topic's words without a key.
- Depth: how much there is to learn from it, rated by the model.
- Trust: set for each source.
- Crowd: votes, compared with the same source's other items only.
- Freshness: halves over days, more slowly for a source that posts rarely.
  Only the daily list uses it.
- Kind: a weight for reading, watching, listening, papers and pictures.

A signal that is unknown is left out of the mean. Some places are kept: for
things to watch, hear or look at, for discovery, and for sources set to show
every post. No source has more than its share. Why, on an item, shows its
score part by part, and Left out lists what did not make it, each with its
reason.

What the owner opens is not recorded. More and Less are counted, and from
three of a kind on, Settings suggests a change, which the owner may apply.

### Discovery

Some places of each list are for what fits none of the topics; Settings says
how many. Such an item comes from one of two kinds of source:

- One marked Discovery on Sources, or with `discover: true` in `config.yaml`.
  It may be about anything, so whatever it posts can have a place, except what
  the model finds empty.
- Any other source, if the item is deep or among the most voted there.

Relevance does not count for these items. Each source has one of the places at
most while there are enough others, and one that had a place waits: its items
count nothing right after, half after three days, and so on, so that the
places go around. An item of a Discovery source that does fit a topic is under
that topic, like any other.

### Data

```
$LIBRARY_DIR/news/
  config.yaml       topics, sources, weights, lists; also editable on the page
  marks.json        what was saved and voted on
  items.json        the items of the last weeks, and their ratings
  sources.json      when each source was read, and its last error
  editions/         one file per list, daily and weekly
  thumbs/           small copies of the pictures
```

`config.yaml`, `marks.json` and `editions/` exist nowhere else; back them up.
Pictures are fetched by the server, and a video's player is loaded from its
site only when the owner presses play.

A daily list takes about 0.4 MB.

### Cost

The first day, with 400 items to rate and both lists to write, cost $0.08 in
December 2026. A day after it has about 200 new items and one list, which comes
to about $0.05, most of it for the summary by `LLM_MODEL`. The log has the
tokens of each request. The key is the one the ideas use, so the news draws on
the same budget; once that is spent, the topics' words rate the items until
there is more.

## Configuration

Copy `.env.template` to `.env`. Publishing from the blog's editor needs
`LLM_API_KEY` and `GIT_TOKEN`, the library `ZOTERO_USER_ID` and
`ZOTERO_API_KEY`, the blog's audio `OPENAI_API_KEY`; everything else has a
default.

| Variable | Default | Description |
|---|---|---|
| `WEBSITE_ADDR` | `0.0.0.0:80` | Listen address |
| `WWW_DIR` | | Folder whose folders are served. Unset serves none |
| `WWW_CORS` | | Comma-separated path prefixes any origin may fetch from, such as `/demos/` |
| `WWW_SITES` | | Comma-separated `host=folder` pairs, such as `golang.design=/www/golang.design`. Each host, and its `www.` name, is served from its folder |
| `LLM_BASE_URL` | `https://api.latere.ai/v1/models` | Lux gateway root |
| `LLM_API_KEY` | | Lux Key |
| `LLM_MODEL` | `anthropic/claude-opus-5.5` | Writes the deep dive and the summaries of the news lists |
| `LLM_TITLE_MODEL` | `anthropic/claude-haiku-5.5` | Titles, slugs, polishing, translation, rating the news |
| `GIT_TOKEN` | | GitHub token that can write to `GIT_REPO` |
| `GIT_REPO` | `changkun/blog` | Target repository, as `owner/repo` |
| `GIT_API_URL` | `https://api.github.com` | GitHub API root; point it at a stand-in, such as `internal/githubtest`, to commit elsewhere |
| `GIT_COMMITTER_NAME` | `Changkun Ou` | Name on the commits |
| `GIT_COMMITTER_EMAIL` | `hi+ideas@changkun.de` | Email on the commits |
| `AUTH_ALLOWED_PRINCIPALS` | | Comma-separated emails or principal ids allowed to log in. Empty rejects every token |
| `AUTH_ALLOWED_CLIENTS` | `changkun-blog` | Comma-separated OAuth client ids whose tokens are accepted |
| `AUTH_URL` | `https://auth.latere.ai` | latere auth issuer |
| `AUTH_JWKS_URL` | `$AUTH_URL/.well-known/jwks.json` | JWKS that verifies tokens |
| `ZOTERO_USER_ID` | | Zotero user id, from zotero.org/settings/keys |
| `ZOTERO_API_KEY` | | Read-only Zotero key: library access only, notes and write off |
| `LIBRARY_DIR` | `/data` | Holds `cache.json`, `state/` and `news/` |
| `SYNC_INTERVAL` | `15m` | Time between syncs, at least `1m` |
| `ZOTERO_API_URL` | `https://api.zotero.org` | Zotero Web API root |
| `RSSHUB_URL` | | RSSHub, which reads sites without feeds for `/news/`. `docker-compose.yml` runs one and sets it. Unset leaves those sites out |
| `AUDIO_DIR` | `/data/audio` | Holds the audio of the blog's pages, served at `/blog/audio/` |
| `OPENAI_API_KEY` | | OpenAI key. It speaks the blog's pages and makes the photos among the deep dives' figures. Unset makes no audio and no photos |
| `LIBRARY_DEV_OWNER` | | `1` makes requests from this machine the owner, for local runs |

## License

MIT | Copyright &copy; 2016 - 2026 [Changkun Ou](https://changkun.de)
