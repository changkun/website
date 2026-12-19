// Copyright 2026 Changkun Ou. All rights reserved.
// Use of this source code is governed by a MIT
// license that can be found in the LICENSE file.

package speech

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// service stands in for OpenAI's Realtime API: it speaks the events a
// session uses, as the service does, and checks what it is sent. Each
// passage is answered with audio of two bytes a character, in three
// pieces, and a transcript that is the passage, or what transcript makes
// of it.
type service struct {
	transcript func(text string) string
	// fail, if set, says what to send in place of the answer to a
	// passage, such as an error.
	fail func(text string) []map[string]any
	// silent makes the service answer nothing to a passage.
	silent bool

	mu          sync.Mutex
	connections int
	settings    []map[string]any
	passages    []string
	largest     int // the most items in a conversation when a response was asked for
	errs        []string
}

func (sv *service) problem(format string, args ...any) {
	sv.mu.Lock()
	sv.errs = append(sv.errs, fmt.Sprintf(format, args...))
	sv.mu.Unlock()
}

func (sv *service) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer key" {
		w.WriteHeader(http.StatusUnauthorized)
		w.Write([]byte(`{"error":{"type":"invalid_request_error","code":"invalid_api_key","message":"Incorrect API key provided: sk-123"}}`))
		return
	}
	if r.URL.Path != "/v1/realtime" || r.URL.Query().Get("model") != Model {
		sv.problem("connected to %s", r.URL)
	}
	s, err := upgrade(w, r)
	if err != nil {
		sv.problem("upgrade: %v", err)
		return
	}
	defer s.close()
	sv.mu.Lock()
	sv.connections++
	sv.mu.Unlock()

	type item struct{ id, text string }
	var conversation []item
	responding := false
	n := 0
	send := func(v map[string]any) {
		if err := writeFrame(s.conn, opText, must(json.Marshal(v)), false); err != nil {
			sv.problem("send: %v", err)
		}
	}
	for {
		data, err := readMasked(s)
		if err != nil {
			return
		}
		var m map[string]any
		json.Unmarshal(data, &m)
		switch m["type"] {
		case "session.update":
			sv.mu.Lock()
			sv.settings = append(sv.settings, m["session"].(map[string]any))
			sv.mu.Unlock()
			send(map[string]any{"type": "session.updated"})
		case "conversation.item.create":
			it := m["item"].(map[string]any)
			text := it["content"].([]any)[0].(map[string]any)["text"].(string)
			conversation = append(conversation, item{it["id"].(string), text})
		case "conversation.item.delete":
			id := m["item_id"].(string)
			i := slices.IndexFunc(conversation, func(it item) bool { return it.id == id })
			if i < 0 {
				send(map[string]any{"type": "error", "error": map[string]any{"type": "invalid_request_error", "code": "item_not_found", "event_id": m["event_id"]}})
				continue
			}
			conversation = slices.Delete(conversation, i, i+1)
		case "response.create":
			if responding {
				sv.problem("a response was asked for while one was being made")
			}
			text := conversation[len(conversation)-1].text
			if got := m["response"].(map[string]any)["max_output_tokens"]; got != float64(tokensFor(text)) {
				sv.problem("max_output_tokens %v for %d characters", got, len([]rune(text)))
			}
			sv.mu.Lock()
			sv.passages = append(sv.passages, text)
			sv.largest = max(sv.largest, len(conversation))
			sv.mu.Unlock()
			if sv.silent {
				continue
			}
			if sv.fail != nil {
				for _, e := range sv.fail(text) {
					send(e)
				}
				continue
			}
			n++
			resp, answer := fmt.Sprintf("resp_%d", n), fmt.Sprintf("item_%d", n)
			// The service mentions other responses' events now and then,
			// such as a late one of the response before.
			send(map[string]any{"type": "response.output_audio.delta", "response_id": "resp_old", "item_id": "x", "delta": "AAAA"})
			send(map[string]any{"type": "response.created", "response": map[string]any{"id": resp, "status": "in_progress"}})
			pcm := make([]byte, 2*len([]rune(text)))
			for i := range pcm {
				pcm[i] = byte(i)
			}
			for _, piece := range [][]byte{pcm[:len(pcm)/3], pcm[len(pcm)/3 : 2*len(pcm)/3], pcm[2*len(pcm)/3:]} {
				send(map[string]any{"type": "response.output_audio.delta", "response_id": resp, "item_id": answer, "delta": base64.StdEncoding.EncodeToString(piece)})
			}
			said := text
			if sv.transcript != nil {
				said = sv.transcript(text)
			}
			send(map[string]any{"type": "response.output_audio_transcript.delta", "response_id": resp, "item_id": answer, "delta": said})
			send(map[string]any{"type": "response.output_audio_transcript.done", "response_id": resp, "item_id": answer, "transcript": said})
			conversation = append(conversation, item{answer, said})
			send(map[string]any{"type": "response.done", "response": map[string]any{
				"id": resp, "status": "completed", "output": []any{map[string]any{"id": answer}},
				"usage": map[string]any{
					"input_token_details":  map[string]any{"text_tokens": 300, "audio_tokens": 0, "cached_tokens_details": map[string]any{"text_tokens": 200}},
					"output_token_details": map[string]any{"text_tokens": 50, "audio_tokens": 400},
				},
			}})
		default:
			sv.problem("unexpected %v", m["type"])
		}
	}
}

// sessions is the number of sessions opened so far.
func (sv *service) sessions() int {
	sv.mu.Lock()
	defer sv.mu.Unlock()
	return sv.connections
}

func must(b []byte, err error) []byte {
	if err != nil {
		panic(err)
	}
	return b
}

// realtime is a Realtime that speaks to sv.
func realtime(t *testing.T, sv *service) *Realtime {
	ts := httptest.NewServer(sv)
	t.Cleanup(func() {
		ts.Close()
		sv.mu.Lock()
		defer sv.mu.Unlock()
		for _, e := range sv.errs {
			t.Error("the service: " + e)
		}
	})
	return &Realtime{Key: "key", URL: ts.URL + "/v1", quiet: time.Second, open: time.Second}
}

func TestRealtimeSpeaksPassagesInOrder(t *testing.T) {
	sv := &service{}
	r := realtime(t, sv)
	s, err := r.Open(context.Background(), "zh")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	passages := []string{"第一段。", "The second, in English.", "第三段，有 English 词。", "第四段。", "第五段。"}
	for _, p := range passages {
		said, err := s.Say(context.Background(), p)
		if err != nil {
			t.Fatal(err)
		}
		if said.Transcript != p || len(said.PCM) != 2*len([]rune(p)) || said.PCM[1] != 1 {
			t.Errorf("said %q in %d bytes", said.Transcript, len(said.PCM))
		}
		want := Usage{InText: 300, InCachedText: 200, OutText: 50, OutAudio: 400}
		if said.Usage != want {
			t.Errorf("usage %+v", said.Usage)
		}
	}
	s.Close()
	time.Sleep(50 * time.Millisecond)
	sv.mu.Lock()
	defer sv.mu.Unlock()
	if !slices.Equal(sv.passages, passages) || sv.connections != 1 {
		t.Errorf("the service heard %q over %d connections", sv.passages, sv.connections)
	}
	// The conversation holds the passage before, its answer, and the
	// passage: nothing older.
	if sv.largest != 3 {
		t.Errorf("a conversation held %d items", sv.largest)
	}
	set := sv.settings[0]
	audio := set["audio"].(map[string]any)
	if set["type"] != "realtime" || fmt.Sprint(set["output_modalities"]) != "[audio]" ||
		audio["input"].(map[string]any)["turn_detection"] != nil ||
		fmt.Sprint(audio["output"]) != "map[format:map[rate:24000 type:audio/pcm] voice:marin]" ||
		fmt.Sprint(set["reasoning"]) != "map[effort:minimal]" ||
		set["instructions"] != instructions {
		t.Errorf("settings %v", set)
	}
}

func TestRealtimeOpensAnotherSessionInTime(t *testing.T) {
	sv := &service{}
	r := realtime(t, sv)
	r.age = time.Nanosecond
	s, err := r.Open(context.Background(), "en")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, p := range []string{"One.", "Two."} {
		if _, err := s.Say(context.Background(), p); err != nil {
			t.Fatal(err)
		}
	}
	sv.mu.Lock()
	defer sv.mu.Unlock()
	if sv.connections != 3 {
		t.Errorf("%d connections, want one to open and one for each passage", sv.connections)
	}
}

func TestRealtimeFailures(t *testing.T) {
	ctx := context.Background()

	// A key the service refuses stops all speaking.
	r := realtime(t, &service{})
	r.Key = "wrong"
	_, err := r.Open(ctx, "en")
	if !errors.Is(err, errStop) || strings.Contains(err.Error(), "sk-123") {
		t.Errorf("a refused key: %v", err)
	}

	// So does a quota the service says is spent, mid-session.
	fails := func(events ...map[string]any) func(string) []map[string]any {
		return func(string) []map[string]any { return events }
	}
	var sv *service
	var s Session
	for _, code := range []string{"insufficient_quota", "credit_balance_exhausted"} {
		sv = &service{fail: fails(map[string]any{"type": "error", "error": map[string]any{"type": "invalid_request_error", "code": code}})}
		s, err = realtime(t, sv).Open(ctx, "en")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Say(ctx, "Text."); !errors.Is(err, errStop) {
			t.Errorf("a spent quota, %s: %v", code, err)
		}
		s.Close()
	}

	// A response cut short by its bound is no passage spoken, and the
	// session is not used again.
	sv = &service{fail: fails(
		map[string]any{"type": "response.created", "response": map[string]any{"id": "resp_1"}},
		map[string]any{"type": "response.done", "response": map[string]any{"id": "resp_1", "status": "incomplete", "status_details": map[string]any{"reason": "max_output_tokens"}}},
	)}
	s, err = realtime(t, sv).Open(ctx, "en")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Say(ctx, "Text."); err == nil || errors.Is(err, errStop) || !strings.Contains(err.Error(), "incomplete max_output_tokens") {
		t.Errorf("a response cut short: %v", err)
	}
	s.Close()

	// A response that failed for a spent quota stops all speaking too.
	sv = &service{fail: fails(
		map[string]any{"type": "response.created", "response": map[string]any{"id": "resp_1"}},
		map[string]any{"type": "response.done", "response": map[string]any{"id": "resp_1", "status": "failed", "status_details": map[string]any{"type": "failed", "error": map[string]any{"type": "insufficient_quota", "code": "insufficient_quota"}}}},
	)}
	s, err = realtime(t, sv).Open(ctx, "en")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Say(ctx, "Text."); !errors.Is(err, errStop) {
		t.Errorf("a response failed for a spent quota: %v", err)
	}
	s.Close()

	// A service that goes quiet ends the passage, here one that begins a
	// response and never ends it.
	for _, sv := range []*service{{silent: true}, {fail: fails(map[string]any{"type": "response.created", "response": map[string]any{"id": "resp_1"}})}} {
		r = realtime(t, sv)
		r.quiet = 100 * time.Millisecond
		s, err = r.Open(ctx, "en")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Say(ctx, "Text."); !errors.Is(err, errQuiet) {
			t.Errorf("a quiet service: %v", err)
		}
		s.Close()
	}

	// A passage that takes too long, though the service keeps talking.
	r = realtime(t, &service{silent: true})
	r.longest = 50 * time.Millisecond
	s, err = r.Open(ctx, "en")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Say(ctx, "Text."); err == nil {
		t.Error("a passage took for ever")
	}
	s.Close()
}

func TestMakeThroughRealtime(t *testing.T) {
	ctx := context.Background()
	p := samplePage("/posts/x/")

	sv := &service{}
	m := NewMaker(t.TempDir(), realtime(t, sv), FakeEncoder{}, quiet)
	res, err := m.Make(ctx, p, "zh", nil)
	if err != nil || !res.Joined || res.Usage.OutAudio != 400*res.Chunks {
		t.Fatalf("Make = %+v, %v", res, err)
	}
	if n := sv.sessions(); n != 1 {
		t.Errorf("one page took %d sessions", n)
	}

	// A voice that sums up a passage in place of reading it gets the
	// passage again in a fresh session, and the page no audio.
	sv = &service{transcript: func(text string) string {
		if strings.HasPrefix(text, "Sentence 0") {
			return "This passage is about words."
		}
		return text
	}}
	m = NewMaker(t.TempDir(), realtime(t, sv), FakeEncoder{}, quiet)
	if _, err := m.Make(ctx, p, "en", nil); err == nil {
		t.Fatal("a page with a passage summed up was made")
	}
	if n := sv.sessions(); n != attempts {
		t.Errorf("%d sessions, want %d", n, attempts)
	}
}

func TestTokensFor(t *testing.T) {
	if tokensFor("abc") != 324 || tokensFor(strings.Repeat("中", 1000)) != 4096 {
		t.Error("tokensFor is off")
	}
	if !reasons("gpt-realtime-2.1-mini") || reasons("gpt-realtime-mini") || reasons("gpt-realtime") {
		t.Error("reasons is off")
	}
}
