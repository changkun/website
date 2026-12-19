// Copyright 2026 Changkun Ou. All rights reserved.
// Use of this source code is governed by a MIT
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"text/tabwriter"

	"changkun.de/x/website/internal/blog"
	"changkun.de/x/website/internal/speech"
)

// startSpeech starts the worker that reads the blog's posts and ideas
// aloud into dir, when there is a key to do it with, a blog checkout to
// read, and lame to encode with.
func startSpeech(ctx context.Context, l *log.Logger, dir string) {
	key, www := os.Getenv("OPENAI_API_KEY"), os.Getenv("WWW_DIR")
	if key == "" || www == "" {
		return
	}
	checkout := filepath.Join(www, "blog")
	if fi, err := os.Stat(filepath.Join(checkout, "content")); err != nil || !fi.IsDir() {
		return
	}
	lame, err := exec.LookPath("lame")
	if err != nil {
		l.Printf("speech: lame is not installed; the blog's audio is not made")
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		l.Printf("speech: %v; the blog's audio is not made", err)
		return
	}
	m := speech.NewMaker(dir, speech.NewRealtime(key), speech.Lame{Path: lame}, l)
	w := speech.NewWorker(m,
		func() (string, error) { return blog.State(checkout) },
		func() ([]speech.Page, error) { return speechPages(checkout, l) },
		l)
	l.Printf("speech: reading the blog's pages aloud into %s, at most %d characters a day", dir, speech.DailyBudget)
	go w.Run(ctx)
}

// speechPages are the pages of the checkout that get audio, newest first:
// posts and ideas, not drafts, dated speech.Since or later.
func speechPages(checkout string, l *log.Logger) ([]speech.Page, error) {
	pages, err := blog.Pages(checkout, func(p *blog.Page) bool {
		return p.Dated() && speech.InScope(p.Date)
	}, l)
	if err != nil {
		return nil, err
	}
	out := make([]speech.Page, len(pages))
	for i, p := range pages {
		out[i] = speech.Page{Path: p.Path, Title: p.Title, TitleZh: p.TitleZh, Date: p.Date, Content: string(p.Content)}
	}
	return out, nil
}

// speak runs the pipeline of the worker once, over the pages of a blog
// checkout, and returns:
//
//	go run . speak -blog ~/dev/changkun.de/blog -out ./data/audio [-only /posts/x/] [-dry] [-fake]
//
// -dry calls nothing and writes nothing: it prints what speaking the
// pages would take, counting only the chunks whose clips are not yet in
// the audio folder. -fake speaks with the stand-in voice, so a page can
// be played end to end without a key. Otherwise it needs OPENAI_API_KEY
// and lame, and is not bound by the worker's daily budget: run -dry
// first.
func speak(ctx context.Context, args []string, stdout io.Writer, l *log.Logger) error {
	flags := flag.NewFlagSet("speak", flag.ContinueOnError)
	flags.SetOutput(stdout)
	checkout := flags.String("blog", "", "a checkout of changkun/blog")
	out := flags.String("out", "./data/audio", "the audio folder, as AUDIO_DIR")
	only := flags.String("only", "", "the address of one page, such as /posts/x/")
	dry := flags.Bool("dry", false, "print what it would take, and call nothing")
	fake := flags.Bool("fake", false, "speak with the stand-in voice, without a key")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *checkout == "" {
		return errors.New("-blog names no checkout")
	}
	pages, err := speechPages(*checkout, l)
	if err != nil {
		return err
	}
	if *only != "" {
		want := "/" + strings.Trim(*only, "/") + "/"
		var kept []speech.Page
		for _, p := range pages {
			if p.Path == want {
				kept = append(kept, p)
			}
		}
		if len(kept) == 0 {
			return fmt.Errorf("no page of %s at %s gets audio", *checkout, want)
		}
		pages = kept
	}

	var synth speech.Synthesizer = speech.StandIn{}
	if !*fake {
		synth = speech.NewRealtime(os.Getenv("OPENAI_API_KEY"))
	}
	if *dry {
		report(stdout, pages, synth.Voice(), speech.NewMaker(*out, synth, nil, l).Missing)
		return nil
	}
	if !*fake && os.Getenv("OPENAI_API_KEY") == "" {
		return errors.New("OPENAI_API_KEY is not set; -dry and -fake need none")
	}
	lame, err := exec.LookPath("lame")
	if err != nil {
		return errors.New("lame is not installed")
	}
	if err := os.MkdirAll(*out, 0o755); err != nil {
		return err
	}
	m := speech.NewMaker(*out, synth, speech.Lame{Path: lame}, l)
	var failed []string
	for _, p := range pages {
		for _, lang := range speech.Langs {
			if _, err := m.Make(ctx, p, lang, nil); err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				l.Printf("speech: %s %s: no audio: %v", p.Path, lang, err)
				failed = append(failed, p.Path+" "+lang)
			}
		}
	}
	if len(failed) > 0 {
		return fmt.Errorf("no audio for %s", strings.Join(failed, ", "))
	}
	return nil
}

// report prints, for each page and language, what speaking the chunks
// left would take, then the totals. left keeps the chunks still to make.
func report(w io.Writer, pages []speech.Page, voice string, left func([]speech.Chunk) []speech.Chunk) {
	type sum struct {
		pages, chunks, chars int
		seconds              float64
		usage                speech.Usage
	}
	add := func(s *sum, chunks []speech.Chunk, lang string) {
		s.pages++
		s.chunks += len(chunks)
		s.chars += speech.Chars(chunks)
		for _, c := range chunks {
			s.seconds += speech.Seconds(c.Text)
		}
		s.usage = s.usage.Add(speech.Estimate(chunks, lang))
	}
	fmt.Fprintf(w, "Prices assumed: %s.\n", speech.Pricing)
	fmt.Fprintf(w, "Pace assumed: English 12.9 characters a second, Chinese 5.8, as calibrated.\n\n")
	var rows bytes.Buffer // the table of pages, shown only with a row in it
	tw := tabwriter.NewWriter(&rows, 0, 0, 2, ' ', tabwriter.AlignRight)
	fmt.Fprintln(tw, "page\tlang\tchunks\tcharacters\tminutes\tcost\t")
	totals := map[string]*sum{}
	shallow := map[string]*sum{} // the ideas without their deep dives
	made := 0                    // page-languages with every clip made
	for _, p := range pages {
		section, _, _ := strings.Cut(strings.TrimPrefix(p.Path, "/"), "/")
		for _, lang := range speech.Langs {
			all := speech.Chunks(speech.Speakable(p, lang, speech.ReadDeepDive), lang, voice)
			chunks := left(all)
			if len(chunks) == 0 {
				if len(all) > 0 {
					made++
				}
				continue
			}
			var one sum
			add(&one, chunks, lang)
			fmt.Fprintf(tw, "%s\t%s\t%d\t%d\t%.1f\t$%.2f\t\n", p.Path, lang, one.chunks, one.chars, one.seconds/60, one.usage.Cost())
			k := section + " " + lang
			if totals[k] == nil {
				totals[k], shallow[k] = &sum{}, &sum{}
			}
			add(totals[k], chunks, lang)
			add(shallow[k], left(speech.Chunks(speech.Speakable(p, lang, false), lang, voice)), lang)
		}
	}
	tw.Flush()
	if len(totals) > 0 {
		w.Write(rows.Bytes())
		fmt.Fprintln(w)
	}
	if made > 0 {
		fmt.Fprintf(w, "%d page-languages have all their clips already and are not listed.\n\n", made)
	}
	if len(totals) == 0 {
		fmt.Fprintln(w, "Nothing is left to make.")
		return
	}
	tw = tabwriter.NewWriter(w, 0, 0, 2, ' ', tabwriter.AlignRight)
	fmt.Fprintln(tw, "totals\tpages\tchunks\tcharacters\tminutes\tcost\t")
	var all sum
	for _, k := range []string{"posts en", "posts zh", "ideas en", "ideas zh"} {
		s := totals[k]
		if s == nil {
			continue
		}
		fmt.Fprintf(tw, "%s\t%d\t%d\t%d\t%.0f\t$%.2f\t\n", k, s.pages, s.chunks, s.chars, s.seconds/60, s.usage.Cost())
		all.pages += s.pages
		all.chunks += s.chunks
		all.chars += s.chars
		all.seconds += s.seconds
		all.usage = all.usage.Add(s.usage)
	}
	fmt.Fprintf(tw, "all\t%d\t%d\t%d\t%.0f\t$%.2f\t\n", all.pages, all.chunks, all.chars, all.seconds/60, all.usage.Cost())
	tw.Flush()

	fmt.Fprintln(w)
	for _, lang := range speech.Langs {
		deep, without := totals["ideas "+lang], shallow["ideas "+lang]
		if deep == nil || deep.chars == 0 {
			continue
		}
		fmt.Fprintf(w, "Deep dives, %s: %.0f%% of the ideas' characters; without them the ideas take %.0f minutes and $%.2f.\n",
			lang, 100*float64(deep.chars-without.chars)/float64(deep.chars), without.seconds/60, without.usage.Cost())
	}
	fmt.Fprintf(w, "At the worker's %d characters a day, what is left takes %d days.\n",
		speech.DailyBudget, (all.chars+speech.DailyBudget-1)/speech.DailyBudget)
}
