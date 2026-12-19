// Copyright 2026 Changkun Ou. All rights reserved.
// Use of this source code is governed by a MIT
// license that can be found in the LICENSE file.

package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"time"

	"changkun.de/x/website/internal/ideas"
)

// figures runs the ideas pipeline's figures step on an idea already
// published, and writes the markdown it would commit, with the figures
// beside it, into a folder, committing nothing:
//
//	website figures -idea content/ideas/2026-04-01-x.md -out /tmp/x
//
// The folder gets index.md, the figure files, and drafts/ with each
// diagram as first drawn and the keyframes of a figure that moves as
// first written, before the model's review of them.
func figures(ctx context.Context, args []string, l *log.Logger) error {
	fs := flag.NewFlagSet("figures", flag.ContinueOnError)
	idea := fs.String("idea", "", "the idea's markdown `file`")
	out := fs.String("out", "", "the `folder` to write the markdown and the figures into")
	lang := fs.String("lang", "en", "the `language` the deep dive was written in, en or zh")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *idea == "" || *out == "" || fs.NArg() > 0 {
		fs.Usage()
		return errors.New("figures needs -idea and -out")
	}
	md, err := os.ReadFile(*idea)
	if err != nil {
		return err
	}
	svc, err := ideas.NewFigures(l)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	t, err := svc.TryFigures(ctx, string(md), *lang)
	if err != nil {
		return err
	}

	if err := os.MkdirAll(filepath.Join(*out, "drafts"), 0o755); err != nil {
		return err
	}
	write := func(name string, data []byte) error {
		l.Printf("figures: writing %s", name)
		return os.WriteFile(filepath.Join(*out, name), data, 0o644)
	}
	if err := write("index.md", []byte(t.Markdown)); err != nil {
		return err
	}
	for _, name := range slices.Sorted(maps.Keys(t.Files)) {
		if err := write(name, t.Files[name]); err != nil {
			return err
		}
	}
	for _, name := range slices.Sorted(maps.Keys(t.Drafts)) {
		if err := write(filepath.Join("drafts", name), t.Drafts[name]); err != nil {
			return err
		}
	}
	l.Printf("figures: %d figure files in %s", len(t.Files), *out)
	return nil
}
