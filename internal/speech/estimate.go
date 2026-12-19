// Copyright 2026 Changkun Ou. All rights reserved.
// Use of this source code is governed by a MIT
// license that can be found in the LICENSE file.

package speech

import (
	"fmt"
	"unicode/utf8"
)

// The prices of gpt-realtime-2.1-mini, in dollars per million tokens, as
// OpenAI published them at https://developers.openai.com/api/docs/pricing,
// read on 2026-12-19.
const (
	priceInText        = 0.60
	priceInCachedText  = 0.06
	priceOutText       = 2.40
	priceInAudio       = 10.00
	priceInCachedAudio = 0.30
	priceOutAudio      = 20.00
)

// audioTokensPerSecond is what the model's speech costs in output tokens:
// one token per 50 ms of an assistant's audio, as OpenAI documents it at
// https://developers.openai.com/api/docs/guides/realtime-costs, which
// the calibration of 2026-12-19 confirmed.
const audioTokensPerSecond = 20

// Pricing states what Cost assumes, for the backfill's estimate.
const Pricing = "gpt-realtime-2.1-mini as published on 2026-12-19, per million tokens: " +
	"audio out $20, text in $0.60 (cached $0.06), text out $2.40; " +
	"speech is 20 audio tokens a second; the passage before stays in the conversation and is billed as text " +
	"(the calibration saw no audio tokens in), the instructions are billed at the full text price"

// Cost is the dollars usage costs at the published prices.
func (u Usage) Cost() float64 {
	cachedText := min(u.InCachedText, u.InText)
	cachedAudio := min(u.InCachedAudio, u.InAudio)
	return (float64(u.InText-cachedText)*priceInText + float64(cachedText)*priceInCachedText +
		float64(u.InAudio-cachedAudio)*priceInAudio + float64(cachedAudio)*priceInCachedAudio +
		float64(u.OutText)*priceOutText + float64(u.OutAudio)*priceOutAudio) / 1e6
}

func (u Usage) String() string {
	return fmt.Sprintf("tokens in: text %d (cached %d), audio %d (cached %d); out: text %d, audio %d; about $%.3f",
		u.InText, u.InCachedText, u.InAudio, u.InCachedAudio, u.OutText, u.OutAudio, u.Cost())
}

// textTokens is about how many tokens text is: a Chinese character about
// one, four other characters about one.
func textTokens(text string) int {
	han, other := 0, 0
	for _, r := range text {
		if cjk(r) {
			han++
		} else {
			other++
		}
	}
	return han + (other+3)/4
}

// Estimate is about what speaking chunks in lang uses, in one session: per
// chunk, its speech and its transcript out, and the instructions, the
// chunk before with its transcript, and the chunk in.
func Estimate(chunks []Chunk, lang string) Usage {
	var u Usage
	prev := 0
	for _, c := range chunks {
		t := textTokens(c.Text)
		u.OutAudio += int(Seconds(c.Text) * audioTokensPerSecond)
		u.OutText += t
		u.InText += textTokens(instructions(lang)) + 2*prev + t
		prev = t
	}
	return u
}

// Chars is the number of characters in chunks.
func Chars(chunks []Chunk) int {
	n := 0
	for _, c := range chunks {
		n += utf8.RuneCountInString(c.Text)
	}
	return n
}
