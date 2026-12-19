// Copyright 2026 Changkun Ou. All rights reserved.
// Use of this source code is governed by a MIT
// license that can be found in the LICENSE file.

package speech

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
)

// socket is a WebSocket (RFC 6455), as much of one as a speech session
// needs: whole messages both ways, messages that arrive in pieces, ping
// and close, no extensions. The standard library has no WebSocket
// client, and this much is shorter than a dependency. It is her-os's,
// whose voice speaks through the same service.
//
// The opening handshake is an ordinary HTTP request, so it goes through
// the same transport as every other request, with its TLS and proxy
// settings; the transport hands the connection over once the server
// has switched protocols.
type socket struct {
	conn  io.ReadWriteCloser
	in    *bufio.Reader
	mask  bool       // a client masks what it sends; a server does not
	write sync.Mutex // one frame at a time
	once  sync.Once
}

const (
	opMore  = 0x0 // the next piece of a message
	opText  = 0x1
	opBytes = 0x2
	opClose = 0x8
	opPing  = 0x9
	opPong  = 0xA
)

// The largest message read. A second of audio is 64 KB as base64, and the
// service sends a response's audio in pieces of a fraction of a second.
const messageLimit = 16 << 20

// dial opens a WebSocket to url (http, https, ws or wss). ctx bounds the
// handshake only; the socket lives until it is closed.
func dial(ctx context.Context, rt http.RoundTripper, url string, header http.Header) (*socket, error) {
	switch {
	case strings.HasPrefix(url, "wss://"):
		url = "https://" + url[len("wss://"):]
	case strings.HasPrefix(url, "ws://"):
		url = "http://" + url[len("ws://"):]
	}
	nonce := make([]byte, 16)
	rand.Read(nonce)
	key := base64.StdEncoding.EncodeToString(nonce)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	for name, values := range header {
		req.Header[name] = values
	}
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "websocket")
	req.Header.Set("Sec-WebSocket-Version", "13")
	req.Header.Set("Sec-WebSocket-Key", key)
	if rt == nil {
		rt = http.DefaultTransport
	}
	// Not an http.Client: its timeout would go on running over the
	// connection once it is handed over, and end the session with it.
	res, err := rt.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusSwitchingProtocols {
		data, _ := io.ReadAll(io.LimitReader(res.Body, 1<<16))
		res.Body.Close()
		return nil, &refusal{status: res.StatusCode, code: errorCode(data)}
	}
	conn, ok := res.Body.(io.ReadWriteCloser)
	if !ok || res.Header.Get("Sec-WebSocket-Accept") != accept(key) {
		res.Body.Close()
		return nil, errors.New("the speech service did not open a WebSocket")
	}
	return &socket{conn: conn, in: bufio.NewReader(conn), mask: true}, nil
}

// refusal is a handshake the service turned down.
type refusal struct {
	status int
	code   string
}

func (r *refusal) Error() string {
	return fmt.Sprintf("the speech service answered %d %s", r.status, r.code)
}

// Unwrap makes a refused key, a refused account or a rate limit stop all
// speaking until later, since every request would be refused alike.
func (r *refusal) Unwrap() error {
	if r.status == http.StatusUnauthorized || r.status == http.StatusForbidden || r.status == http.StatusTooManyRequests {
		return errStop
	}
	return nil
}

// errorCode pulls the code of an error answer out of it. Only the code
// is kept: a message may quote what was sent.
func errorCode(data []byte) string {
	var e struct {
		Error struct {
			Type string `json:"type"`
			Code string `json:"code"`
		} `json:"error"`
	}
	json.Unmarshal(data, &e)
	if e.Error.Code != "" {
		return e.Error.Code
	}
	return e.Error.Type
}

// accept is the answer a server gives to a handshake's key.
func accept(key string) string {
	sum := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	return base64.StdEncoding.EncodeToString(sum[:])
}

// send writes v as one text message.
func (s *socket) send(v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return s.frame(opText, data)
}

func (s *socket) frame(op byte, payload []byte) error {
	s.write.Lock()
	defer s.write.Unlock()
	return writeFrame(s.conn, op, payload, s.mask)
}

// read returns the next message. Pings are answered on the way; a close
// from the other side ends the socket with io.EOF.
func (s *socket) read() ([]byte, error) {
	var msg []byte
	started := false
	for {
		fin, op, payload, err := readFrame(s.in, messageLimit-len(msg))
		if err != nil {
			return nil, err
		}
		switch op {
		case opPing:
			if err := s.frame(opPong, payload); err != nil {
				return nil, err
			}
			continue
		case opPong:
			continue
		case opClose:
			if len(payload) > 2 {
				payload = payload[:2]
			}
			s.once.Do(func() {
				s.frame(opClose, payload)
				s.conn.Close()
			})
			return nil, io.EOF
		case opText, opBytes:
			if started {
				return nil, errors.New("websocket: a new message began inside another")
			}
			started, msg = true, payload
		case opMore:
			if !started {
				return nil, errors.New("websocket: the rest of a message that never began")
			}
			msg = append(msg, payload...)
		default:
			return nil, fmt.Errorf("websocket: unknown frame %#x", op)
		}
		if fin {
			return msg, nil
		}
	}
}

// close says goodbye and closes the connection, without waiting for the
// other side's answer.
func (s *socket) close() {
	s.once.Do(func() {
		s.frame(opClose, []byte{0x03, 0xE8}) // 1000: done
		s.conn.Close()
	})
}

// writeFrame writes one whole frame in one write.
func writeFrame(w io.Writer, op byte, payload []byte, mask bool) error {
	head := make([]byte, 0, 14+len(payload))
	head = append(head, 0x80|op)
	var bit byte
	if mask {
		bit = 0x80
	}
	switch n := len(payload); {
	case n < 126:
		head = append(head, bit|byte(n))
	case n <= 0xFFFF:
		head = binary.BigEndian.AppendUint16(append(head, bit|126), uint16(n))
	default:
		head = binary.BigEndian.AppendUint64(append(head, bit|127), uint64(n))
	}
	if !mask {
		_, err := w.Write(append(head, payload...))
		return err
	}
	var key [4]byte
	rand.Read(key[:])
	head = append(head, key[:]...)
	for i, b := range payload {
		head = append(head, b^key[i&3])
	}
	_, err := w.Write(head)
	return err
}

// readFrame reads one frame and unmasks it if it was masked.
func readFrame(r *bufio.Reader, limit int) (fin bool, op byte, payload []byte, err error) {
	var h [2]byte
	if _, err = io.ReadFull(r, h[:]); err != nil {
		return
	}
	if h[0]&0x70 != 0 {
		// No extension was asked for, so none may be in use.
		return false, 0, nil, errors.New("websocket: a frame with reserved bits set")
	}
	fin, op = h[0]&0x80 != 0, h[0]&0x0F
	masked := h[1]&0x80 != 0
	n := uint64(h[1] & 0x7F)
	switch n {
	case 126:
		var b [2]byte
		if _, err = io.ReadFull(r, b[:]); err != nil {
			return
		}
		n = uint64(binary.BigEndian.Uint16(b[:]))
	case 127:
		var b [8]byte
		if _, err = io.ReadFull(r, b[:]); err != nil {
			return
		}
		n = binary.BigEndian.Uint64(b[:])
	}
	if n > uint64(max(limit, 0)) {
		return false, 0, nil, errors.New("websocket: a message too large")
	}
	var key [4]byte
	if masked {
		if _, err = io.ReadFull(r, key[:]); err != nil {
			return
		}
	}
	payload = make([]byte, n)
	if _, err = io.ReadFull(r, payload); err != nil {
		return
	}
	if masked {
		for i := range payload {
			payload[i] ^= key[i&3]
		}
	}
	return
}
