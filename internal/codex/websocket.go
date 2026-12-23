package codex

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
)

// webSocket carries the app server's JSON messages over the WebSocket that
// codex app-server proxy relays on its standard input and output. Each
// Write sends one text message, and Read returns the payloads of the
// messages it receives, one after another.
type webSocket struct {
	r    *bufio.Reader
	w    io.Writer
	mu   sync.Mutex
	rest []byte
}

// dialWebSocket sends the opening handshake on w and reads the reply on r.
func dialWebSocket(r io.Reader, w io.Writer) (*webSocket, error) {
	nonce := make([]byte, 16)
	_, _ = rand.Read(nonce)
	key := base64.StdEncoding.EncodeToString(nonce)
	request := "GET / HTTP/1.1\r\nHost: localhost\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: " + key + "\r\nSec-WebSocket-Version: 13\r\n\r\n"
	if _, err := io.WriteString(w, request); err != nil {
		return nil, err
	}
	br := bufio.NewReader(r)
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		return nil, fmt.Errorf("codex app-server proxy: reading the WebSocket handshake: %w", err)
	}
	resp.Body.Close()
	sum := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	if resp.StatusCode != http.StatusSwitchingProtocols || resp.Header.Get("Sec-WebSocket-Accept") != base64.StdEncoding.EncodeToString(sum[:]) {
		return nil, fmt.Errorf("codex app-server proxy: the WebSocket handshake failed with %s", resp.Status)
	}
	return &webSocket{r: br, w: w}, nil
}

// Write sends p, without a trailing newline, as one masked text message,
// as a client must.
func (s *webSocket) Write(p []byte) (int, error) {
	if err := s.send(0x1, bytes.TrimRight(p, "\n")); err != nil {
		return 0, err
	}
	return len(p), nil
}

func (s *webSocket) send(opcode byte, payload []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	frame := []byte{0x80 | opcode}
	switch n := len(payload); {
	case n < 126:
		frame = append(frame, 0x80|byte(n))
	case n <= 0xffff:
		frame = append(frame, 0x80|126)
		frame = binary.BigEndian.AppendUint16(frame, uint16(n))
	default:
		frame = append(frame, 0x80|127)
		frame = binary.BigEndian.AppendUint64(frame, uint64(n))
	}
	mask := make([]byte, 4)
	_, _ = rand.Read(mask)
	frame = append(frame, mask...)
	for i, b := range payload {
		frame = append(frame, b^mask[i%4])
	}
	_, err := s.w.Write(frame)
	return err
}

// Read returns the payload of the next data frame, and a newline after
// each whole message, so that a JSON decoder reads one message at a time. It
// answers a ping, and ends at a close.
func (s *webSocket) Read(p []byte) (int, error) {
	for len(s.rest) == 0 {
		fin, opcode, payload, err := s.frame()
		if err != nil {
			return 0, err
		}
		switch opcode {
		case 0x0, 0x1, 0x2:
			s.rest = payload
			if fin {
				s.rest = append(s.rest, '\n')
			}
		case 0x8:
			return 0, io.EOF
		case 0x9:
			if err := s.send(0xA, payload); err != nil {
				return 0, err
			}
		}
	}
	n := copy(p, s.rest)
	s.rest = s.rest[n:]
	return n, nil
}

func (s *webSocket) frame() (fin bool, opcode byte, payload []byte, err error) {
	var head [2]byte
	if _, err := io.ReadFull(s.r, head[:]); err != nil {
		return false, 0, nil, err
	}
	n := uint64(head[1] & 0x7f)
	switch n {
	case 126:
		var ext [2]byte
		if _, err := io.ReadFull(s.r, ext[:]); err != nil {
			return false, 0, nil, err
		}
		n = uint64(binary.BigEndian.Uint16(ext[:]))
	case 127:
		var ext [8]byte
		if _, err := io.ReadFull(s.r, ext[:]); err != nil {
			return false, 0, nil, err
		}
		n = binary.BigEndian.Uint64(ext[:])
	}
	if n > 1<<26 {
		return false, 0, nil, errors.New("codex app-server proxy: a WebSocket message is too large")
	}
	var mask []byte
	if head[1]&0x80 != 0 {
		mask = make([]byte, 4)
		if _, err := io.ReadFull(s.r, mask); err != nil {
			return false, 0, nil, err
		}
	}
	payload = make([]byte, n)
	if _, err := io.ReadFull(s.r, payload); err != nil {
		return false, 0, nil, err
	}
	if mask != nil {
		for i := range payload {
			payload[i] ^= mask[i%4]
		}
	}
	return head[0]&0x80 != 0, head[0] & 0x0f, payload, nil
}

// proxyMessages is a WebSocket over the proxy's standard input and output.
func proxyMessages(out io.Reader, in io.Writer) (io.Reader, io.Writer, error) {
	ws, err := dialWebSocket(out, in)
	if err != nil {
		return nil, nil, err
	}
	return ws, ws, nil
}
