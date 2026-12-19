// Copyright 2026 Changkun Ou. All rights reserved.
// Use of this source code is governed by a MIT
// license that can be found in the LICENSE file.

package speech

import (
	"bytes"
	"context"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestDurationCountsFrames(t *testing.T) {
	mp3, err := FakeEncoder{}.Encode(context.Background(), silence(1))
	if err != nil {
		t.Fatal(err)
	}
	// 24,000 samples take 42 frames of 576 samples.
	if d, err := Duration(mp3); err != nil || d != 42*576/24000.0 {
		t.Errorf("Duration = %v, %v", d, err)
	}
	bad := map[string][]byte{
		"empty":       nil,
		"an ID3 tag":  append([]byte("ID3\x04\x00\x00\x00\x00\x00\x00"), mp3...),
		"cut short":   mp3[:len(mp3)-10],
		"not a frame": append(append([]byte{}, mp3...), 'x', 'y', 'z', 'w'),
		"a Xing header": func() []byte {
			b := append([]byte{}, mp3...)
			copy(b[36:], "Xing")
			return b
		}(),
		"another rate": append(append([]byte{}, mp3...), append([]byte{0xFF, 0xF3, 0x68, 0xC4}, make([]byte, 140)...)...),
	}
	for name, data := range bad {
		if _, err := Duration(data); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

// tone is a second of a 440 Hz sine at Rate, as 16-bit samples.
func tone(seconds float64) []byte {
	n := int(seconds * Rate)
	pcm := make([]byte, 2*n)
	for i := range n {
		v := int16(8000 * math.Sin(2*math.Pi*440*float64(i)/Rate))
		pcm[2*i], pcm[2*i+1] = byte(v), byte(v>>8)
	}
	return pcm
}

// TestLame runs only where lame is installed: it checks that what lame
// writes is what the rest takes it to be, and, where ffprobe is
// installed, that ffprobe agrees on how long it plays.
func TestLame(t *testing.T) {
	path, err := exec.LookPath("lame")
	if err != nil {
		t.Skip("lame is not installed")
	}
	mp3, err := Lame{Path: path}.Encode(context.Background(), tone(2))
	if err != nil {
		t.Fatal(err)
	}
	d, err := Duration(mp3)
	if err != nil {
		t.Fatal(err)
	}
	if d < 2 || d > 2.1 {
		t.Errorf("two seconds play for %v s", d)
	}
	if !bytes.HasPrefix(mp3, frameHeader[:3]) || len(mp3)%144 != 0 {
		t.Errorf("not frames of 144 bytes at 48 kbps and 24 kHz: % x, %d bytes", mp3[:4], len(mp3))
	}
	probe, err := exec.LookPath("ffprobe")
	if err != nil {
		return
	}
	name := filepath.Join(t.TempDir(), "a.mp3")
	if err := os.WriteFile(name, mp3, 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(probe, "-v", "error", "-show_entries", "format=duration", "-of", "csv=p=0", name).Output()
	if err != nil {
		t.Fatal(err)
	}
	got, err := strconv.ParseFloat(strings.TrimSpace(string(out)), 64)
	if err != nil || math.Abs(got-d) > 0.001 {
		t.Errorf("ffprobe says %s s, Duration %v s", out, d)
	}
}
