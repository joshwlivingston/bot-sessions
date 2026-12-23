package codex

import (
	"bufio"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"testing"
)

func TestWebSocket(t *testing.T) {
	t.Parallel()
	for _, accept := range []bool{true, false} {
		client, server := net.Pipe()
		got := make(chan string, 1)
		go func() {
			defer server.Close()
			r := bufio.NewReader(server)
			req, err := http.ReadRequest(r)
			if err != nil {
				got <- err.Error()
				return
			}
			key := "wrong"
			if accept {
				sum := sha1.Sum([]byte(req.Header.Get("Sec-WebSocket-Key") + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
				key = base64.StdEncoding.EncodeToString(sum[:])
			}
			fmt.Fprintf(server, "HTTP/1.1 101 Switching Protocols\r\nSec-WebSocket-Accept: %s\r\n\r\n", key)
			if !accept {
				return
			}
			head := make([]byte, 6)
			if _, err := io.ReadFull(r, head); err != nil || head[0] != 0x81 || head[1]&0x80 == 0 {
				got <- fmt.Sprintf("frame head %x, %v", head, err)
				return
			}
			payload := make([]byte, head[1]&0x7f)
			_, _ = io.ReadFull(r, payload)
			for i := range payload {
				payload[i] ^= head[2+i%4]
			}
			got <- string(payload)
			// A ping, then the reply in two fragments.
			_, _ = server.Write([]byte{0x89, 0})
			pong := make([]byte, 6)
			_, _ = io.ReadFull(r, pong)
			_, _ = server.Write(append([]byte{0x01, 5}, `{"id"`...))
			_, _ = server.Write(append([]byte{0x80, 4}, `:1}`+" "...))
		}()
		ws, err := dialWebSocket(client, client)
		if !accept {
			if err == nil {
				t.Error("dialWebSocket accepted a wrong Sec-WebSocket-Accept")
			}
			client.Close()
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if err := json.NewEncoder(ws).Encode(map[string]int{"id": 1}); err != nil {
			t.Fatal(err)
		}
		if sent := <-got; sent != `{"id":1}` {
			t.Errorf("the server got %q, want the message without its newline", sent)
		}
		var reply struct{ ID int }
		if err := json.NewDecoder(ws).Decode(&reply); err != nil || reply.ID != 1 {
			t.Errorf("reply %+v, %v, want id 1 from two fragments", reply, err)
		}
		client.Close()
	}
}
