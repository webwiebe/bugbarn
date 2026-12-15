package mail

import (
	"bufio"
	"context"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// quitFailingSMTP accepts the whole message and then drops the connection when
// the client says QUIT. It counts the connections it served.
func quitFailingSMTP(t *testing.T, connections *atomic.Int32) (host string, port int) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			connections.Add(1)
			go func() {
				defer conn.Close()
				_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
				r := bufio.NewReader(conn)
				say := func(s string) { _, _ = conn.Write([]byte(s + "\r\n")) }
				say("220 test ESMTP")
				inData := false
				for {
					line, err := r.ReadString('\n')
					if err != nil {
						return
					}
					line = strings.TrimRight(line, "\r\n")
					upper := strings.ToUpper(line)
					switch {
					case inData && line == ".":
						inData = false
						say("250 queued")
					case inData:
					case strings.HasPrefix(upper, "EHLO"):
						say("250 test")
					case upper == "DATA":
						inData = true
						say("354 go ahead")
					case upper == "QUIT":
						return // drop the connection without the 221
					default:
						say("250 ok")
					}
				}
			}()
		}
	}()
	addr := ln.Addr().(*net.TCPAddr)
	return addr.IP.String(), addr.Port
}

// The server has taken the message once it answers 250 after DATA. A QUIT that
// then fails does not undo that, and a retry would deliver the mail twice.
func TestAQuitErrorAfterDataIsNoFailedDelivery(t *testing.T) {
	var connections atomic.Int32
	host, port := quitFailingSMTP(t, &connections)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := Send(ctx, mailCfg(host, port), "ops@example.com", "subject", "plain", "<p>html</p>"); err != nil {
		t.Fatalf("send failed after the server accepted the message: %v", err)
	}
	if n := connections.Load(); n != 1 {
		t.Fatalf("server saw %d connections, want 1 (a retry delivers the mail twice)", n)
	}
}
