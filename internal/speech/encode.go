// Copyright 2026 Changkun Ou. All rights reserved.
// Use of this source code is governed by a MIT
// license that can be found in the LICENSE file.

package speech

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"syscall"
)

// Rate is the sample rate of the speech: 16-bit signed mono samples,
// little-endian, 24,000 a second, as the Realtime API sends them.
const Rate = 24000

// bitrate is the MP3's, in kilobits a second. 48 kbps mono at 24 kHz
// keeps speech clear to the ear, since the voice is made at 24 kHz and
// holds nothing above 12 kHz to lose, and it costs 6 kB a second, 360 kB
// a minute. At this rate every frame is 144 bytes long with no padding
// (72 × 48,000 / 24,000), so the joined file's size gives its duration
// to the frame: a browser that reckons duration from size and bitrate,
// as it does for an MP3 without a Xing header, gets it right.
const bitrate = 48

// An Encoder turns speech, as samples at Rate, into constant-bitrate MP3
// frames with no tag of any kind, so that clips can be joined by putting
// their bytes one after the other.
type Encoder interface {
	Encode(ctx context.Context, pcm []byte) ([]byte, error)
}

// Lame encodes with the lame binary at Path.
type Lame struct{ Path string }

// lameArgs read raw samples at Rate from standard input and write MP3 at
// bitrate to standard output, at the same rate, in mono, with no Xing or
// LAME header (-t) and no ID3 tag, which lame writes only when asked.
var lameArgs = []string{
	"-r", "-s", "24", "--bitwidth", "16", "--signed", "--little-endian",
	"-m", "m", "-b", strconv.Itoa(bitrate), "--cbr", "--resample", "24", "-t", "--quiet", "-", "-",
}

func (l Lame) Encode(ctx context.Context, pcm []byte) ([]byte, error) {
	var out, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, l.Path, lameArgs...)
	cmd.Stdin = bytes.NewReader(pcm)
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	// Encoding takes a CPU for a moment; the site, which shares it,
	// goes first.
	syscall.Setpriority(syscall.PRIO_PROCESS, cmd.Process.Pid, 19)
	if err := cmd.Wait(); err != nil {
		return nil, fmt.Errorf("lame: %v: %s", err, bytes.TrimSpace(stderr.Bytes()))
	}
	if _, err := Duration(out.Bytes()); err != nil {
		return nil, fmt.Errorf("lame: %v", err)
	}
	return out.Bytes(), nil
}

// FakeEncoder stands in for lame in tests: it writes MP3 frames of the
// same format, 144 bytes each, one per 576 samples, which hold no sound.
type FakeEncoder struct{}

// frameHeader is the header of an MPEG-2 Layer III frame at 48 kbps and
// 24 kHz, mono, without CRC, as lame writes it.
var frameHeader = []byte{0xFF, 0xF3, 0x64, 0xC4}

func (FakeEncoder) Encode(ctx context.Context, pcm []byte) ([]byte, error) {
	samples := len(pcm) / 2
	frames := (samples + 575) / 576
	out := make([]byte, 0, frames*144)
	for range frames {
		out = append(out, frameHeader...)
		out = append(out, make([]byte, 140)...)
	}
	return out, nil
}

// Layer III bitrates in kbps by index, for MPEG-1 and for MPEG-2 and 2.5.
var (
	bitrates1 = [16]int{0, 32, 40, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320, 0}
	bitrates2 = [16]int{0, 8, 16, 24, 32, 40, 48, 56, 64, 80, 96, 112, 128, 144, 160, 0}
)

// Duration is how long MP3 audio plays, counted frame by frame. It fails
// unless data is Layer III frames from its first byte to its last, at
// one sample rate, with no ID3 tag or Xing header, which joining would
// carry into the middle of a stream.
func Duration(data []byte) (float64, error) {
	samples, rate, err := frames(data)
	if err != nil {
		return 0, err
	}
	return float64(samples) / float64(rate), nil
}

// frames counts the samples of MP3 audio and tells their rate, under the
// rules of Duration.
func frames(data []byte) (samples, rate int, err error) {
	if len(data) == 0 {
		return 0, 0, errors.New("no audio")
	}
	if bytes.HasPrefix(data, []byte("ID3")) {
		return 0, 0, errors.New("the audio has an ID3 tag")
	}
	for at := 0; at < len(data); {
		if len(data)-at < 4 {
			return 0, 0, fmt.Errorf("a broken frame at byte %d", at)
		}
		h := data[at : at+4]
		if h[0] != 0xFF || h[1]&0xE0 != 0xE0 {
			return 0, 0, fmt.Errorf("no frame at byte %d", at)
		}
		version, layer := h[1]>>3&3, h[1]>>1&3
		if layer != 1 || version == 1 {
			return 0, 0, fmt.Errorf("a frame at byte %d is not MPEG Layer III", at)
		}
		bi, ri, pad := int(h[2]>>4), int(h[2]>>2&3), int(h[2]>>1&1)
		if ri == 3 {
			return 0, 0, fmt.Errorf("a frame at byte %d has no sample rate", at)
		}
		var kbps, sr, perFrame, coef int
		switch version {
		case 3: // MPEG-1
			kbps, sr, perFrame, coef = bitrates1[bi], [3]int{44100, 48000, 32000}[ri], 1152, 144
		case 2: // MPEG-2
			kbps, sr, perFrame, coef = bitrates2[bi], [3]int{22050, 24000, 16000}[ri], 576, 72
		default: // MPEG-2.5
			kbps, sr, perFrame, coef = bitrates2[bi], [3]int{11025, 12000, 8000}[ri], 576, 72
		}
		if kbps == 0 {
			return 0, 0, fmt.Errorf("a frame at byte %d has no bitrate", at)
		}
		if rate != 0 && sr != rate {
			return 0, 0, fmt.Errorf("the sample rate changes at byte %d", at)
		}
		rate = sr
		size := coef*kbps*1000/sr + pad
		if at+size > len(data) {
			return 0, 0, fmt.Errorf("the last frame, at byte %d, is cut short", at)
		}
		if at == 0 && (bytes.Contains(data[:size], []byte("Xing")) || bytes.Contains(data[:size], []byte("Info"))) {
			return 0, 0, errors.New("the audio has a Xing header")
		}
		samples += perFrame
		at += size
	}
	return samples, rate, nil
}

// silence is n seconds of silence as samples at Rate.
func silence(seconds float64) []byte {
	return make([]byte, 2*int(seconds*Rate))
}
