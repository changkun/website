// Copyright 2026 Changkun Ou. All rights reserved.
// Use of this source code is governed by a MIT
// license that can be found in the LICENSE file.

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"changkun.de/x/website/internal/speech"
)

func TestSpeakDry(t *testing.T) {
	var out bytes.Buffer
	l := log.New(io.Discard, "", 0)
	blog := filepath.Join("internal", "blog", "testdata", "site")
	dir := filepath.Join(t.TempDir(), "audio")
	if err := speak(context.Background(), []string{"-blog", blog, "-out", dir, "-dry"}, &out, l); err != nil {
		t.Fatal(err)
	}
	// Only the page dated 2026 gets audio; -dry writes nothing.
	for _, want := range []string{"Prices assumed:", "/ideas/idea-one/", "ideas en", "ideas zh", "Deep dives, en:"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("-dry does not say %q:\n%s", want, out.String())
		}
	}
	if strings.Contains(out.String(), "/posts/hello/") {
		t.Errorf("-dry counts a page from before %v", speech.Since)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("-dry made the folder: %v", err)
	}
	if err := speak(context.Background(), []string{"-blog", blog, "-only", "/posts/hello/", "-dry"}, &out, l); err == nil {
		t.Error("-only took a page that gets no audio")
	}
}

func TestSpeakFake(t *testing.T) {
	if _, err := exec.LookPath("lame"); err != nil {
		t.Skip("lame is not installed")
	}
	l := log.New(io.Discard, "", 0)
	dir := t.TempDir()
	blog := filepath.Join("internal", "blog", "testdata", "site")
	if err := speak(context.Background(), []string{"-blog", blog, "-out", dir, "-only", "ideas/idea-one", "-fake"}, io.Discard, l); err != nil {
		t.Fatal(err)
	}
	for _, lang := range speech.Langs {
		b, err := os.ReadFile(filepath.Join(dir, speech.ManifestName("/ideas/idea-one/", lang)))
		if err != nil {
			t.Fatal(err)
		}
		var m speech.Manifest
		if err := json.Unmarshal(b, &m); err != nil {
			t.Fatal(err)
		}
		audio, err := os.ReadFile(filepath.Join(dir, m.Audio))
		if err != nil {
			t.Fatal(err)
		}
		if d, err := speech.Duration(audio); err != nil || d != m.Duration || m.Voice != "stand-in" {
			t.Errorf("%s: %s plays %v s, the manifest says %v (%v)", lang, m.Audio, d, m.Duration, err)
		}
	}
}
