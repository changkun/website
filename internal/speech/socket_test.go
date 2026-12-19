// Copyright 2026 Changkun Ou. All rights reserved.
// Use of this source code is governed by a MIT
// license that can be found in the LICENSE file.

package speech

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// upgrade is the server's half of the handshake, for the stand-ins: it
// takes the connection over and answers as a WebSocket server, which
// does not mask what it sends and insists that the client does.
func upgrade(w http.ResponseWriter, r *http.Request) (*socket, error) {
	if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") || r.Header.Get("Sec-WebSocket-Version") != "13" {
		return nil, errors.New("not a WebSocket handshake")
	}
	if r.Header.Get("Sec-WebSocket-Extensions") != "" {
		return nil, errors.New("asked for an extension")
	}
	key := r.Header.Get("Sec-WebSocket-Key")
	conn, rw, err := http.NewResponseController(w).Hijack()
	if err != nil {
		return nil, err
	}
	rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: " + accept(key) + "\r\n\r\n")
	rw.Flush()
	return &socket{conn: conn, in: rw.Reader}, nil
}

// readMasked reads a message from a client and fails unless every frame
// of it was masked, as a server must.
func readMasked(s *socket) ([]byte, error) {
	var msg []byte
	for {
		peek, err := s.in.Peek(2)
		if err != nil {
			return nil, err
		}
		if peek[1]&0x80 == 0 {
			return nil, errors.New("the client sent a frame without a mask")
		}
		fin, op, payload, err := readFrame(s.in, messageLimit)
		if err != nil {
			return nil, err
		}
		switch op {
		case opClose:
			s.close()
			return nil, io.EOF
		case opPing, opPong:
			continue
		}
		msg = append(msg, payload...)
		if fin {
			return msg, nil
		}
	}
}

func TestASocketTalksToAServer(t *testing.T) {
	type got struct {
		auth string
		msgs []string
		err  error
	}
	done := make(chan got, 1)
	sent := make(chan struct{})
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		g := got{auth: r.Header.Get("Authorization")}
		s, err := upgrade(w, r)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			done <- got{err: err}
			return
		}
		for range 2 {
			msg, err := readMasked(s)
			if err != nil {
				g.err = err
				break
			}
			g.msgs = append(g.msgs, string(msg))
		}
		// A message in three pieces with a ping in between, then a long
		// one (two bytes of length) and a longer one (eight bytes).
		s.conn.Write(append([]byte{opText, 5}, `{"a":`...))
		writeFrame(s.conn, opPing, []byte("hi"), false)
		s.conn.Write([]byte{opMore, 2, '1', ','})
		writeFrame(s.conn, 0x80|opMore, []byte(`"b":2}`), false)
		writeFrame(s.conn, opText, bytes.Repeat([]byte("x"), 300), false)
		writeFrame(s.conn, opText, bytes.Repeat([]byte("y"), 70000), false)
		// The pong comes back masked, with what the ping carried.
		_, op, payload, err := readFrame(s.in, 100)
		if g.err == nil && (op != opPong || string(payload) != "hi") {
			g.err = errors.New("no pong: " + string(payload))
		}
		close(sent)
		writeFrame(s.conn, opClose, []byte{0x03, 0xE8}, false)
		readMasked(s) // the client's answer to the close
		done <- g
	}))
	defer ts.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	s, err := dial(ctx, nil, "ws"+strings.TrimPrefix(ts.URL, "http"), http.Header{"Authorization": {"Bearer k"}})
	// The handshake's deadline is over once it is done; the socket stays.
	cancel()
	if err != nil {
		t.Fatal(err)
	}
	if err := s.send(map[string]string{"type": "one"}); err != nil {
		t.Fatal(err)
	}
	if err := s.send(map[string]string{"type": strings.Repeat("z", 200)}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`{"a":1,"b":2}`, strings.Repeat("x", 300), strings.Repeat("y", 70000)} {
		msg, err := s.read()
		if err != nil {
			t.Fatal(err)
		}
		if string(msg) != want {
			t.Errorf("read %.40q, want %.40q", msg, want)
		}
	}
	<-sent
	if _, err := s.read(); err != io.EOF {
		t.Errorf("after a close: %v, want io.EOF", err)
	}
	g := <-done
	if g.err != nil {
		t.Fatal(g.err)
	}
	if g.auth != "Bearer k" || len(g.msgs) != 2 || g.msgs[0] != `{"type":"one"}` || len(g.msgs[1]) != 211 {
		t.Errorf("the server got %q and %q", g.auth, g.msgs)
	}
}

func TestASocketThatIsRefused(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		w.Write([]byte(`{"error":{"type":"invalid_request_error","code":"invalid_api_key","message":"Incorrect API key provided: sk-123"}}`))
	}))
	defer ts.Close()
	_, err := dial(context.Background(), nil, ts.URL, nil)
	var r *refusal
	if !errors.As(err, &r) || r.status != 401 || r.code != "invalid_api_key" {
		t.Fatalf("err = %v", err)
	}
	// What the service said is not passed on: it may quote what it was sent.
	if strings.Contains(err.Error(), "sk-123") {
		t.Errorf("the refusal carries the service's message: %v", err)
	}

	// A server that answers an ordinary page is not a WebSocket.
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer plain.Close()
	if _, err := dial(context.Background(), nil, plain.URL, nil); err == nil {
		t.Error("a plain answer was taken for a WebSocket")
	}
}

func TestAFrameTooLargeIsRefused(t *testing.T) {
	var buf bytes.Buffer
	writeFrame(&buf, opText, make([]byte, 200), false)
	if _, _, _, err := readFrame(bufio.NewReader(&buf), 100); err == nil {
		t.Error("a frame over the limit was read")
	}
}
