// Copyright 2026 Changkun Ou. All rights reserved.
// Use of this source code is governed by a MIT
// license that can be found in the LICENSE file.

package ideas

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"
)

// A renderer draws a sanitized SVG as a PNG width pixels wide, so that a
// model can see what it drew.
type renderer func(ctx context.Context, svg []byte, width int) ([]byte, error)

// Limits on a render.
const (
	renderTimeout  = 30 * time.Second
	maxRenderBytes = 8 << 20
)

// findRenderer returns a renderer for the first SVG renderer on PATH,
// resvg or rsvg-convert, or nil if there is neither, in which case
// diagrams are published without review. resvg is told the Droid faces
// the production image installs for the generic families; where they are
// missing, the site's font stacks name faces found first.
func findRenderer() renderer {
	if path, err := exec.LookPath("resvg"); err == nil {
		return commandRenderer(func(in, out string, width int) []string {
			return []string{path, "--width", strconv.Itoa(width), "--background", "white",
				"--font-family", "Droid Sans", "--sans-serif-family", "Droid Sans",
				"--serif-family", "Droid Serif", "--monospace-family", "Droid Sans Mono",
				in, out}
		})
	}
	if path, err := exec.LookPath("rsvg-convert"); err == nil {
		return commandRenderer(func(in, out string, width int) []string {
			return []string{path, "--width", strconv.Itoa(width), "--background-color", "white",
				"--output", out, in}
		})
	}
	return nil
}

// commandRenderer renders with the command args returns for an input
// file, an output file and a width, in a folder of its own.
func commandRenderer(args func(in, out string, width int) []string) renderer {
	return func(ctx context.Context, svg []byte, width int) ([]byte, error) {
		ctx, cancel := context.WithTimeout(ctx, renderTimeout)
		defer cancel()
		dir, err := os.MkdirTemp("", "figure-")
		if err != nil {
			return nil, err
		}
		defer os.RemoveAll(dir)
		in, out := filepath.Join(dir, "in.svg"), filepath.Join(dir, "out.png")
		if err := os.WriteFile(in, svg, 0o600); err != nil {
			return nil, err
		}
		a := args(in, out, width)
		var stderr bytes.Buffer
		cmd := exec.CommandContext(ctx, a[0], a[1:]...)
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			return nil, fmt.Errorf("%s: %w: %s", filepath.Base(a[0]), err, bytes.TrimSpace(stderr.Bytes()))
		}
		png, err := os.ReadFile(out)
		if err != nil {
			return nil, err
		}
		if len(png) > maxRenderBytes || !bytes.HasPrefix(png, []byte("\x89PNG")) {
			return nil, errors.New("the render is not a PNG of a usable size")
		}
		return png, nil
	}
}
