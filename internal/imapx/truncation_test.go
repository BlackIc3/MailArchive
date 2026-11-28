//go:build !race

// This test is excluded under -race: when a literal ends early, go-imap's
// reader goroutine resumes parsing on the same buffer the consumer just read
// from – a race inside the library's error path (the connection is already
// dead, so no data can be mixed up). Our own code is race-tested elsewhere.

package imapx

import (
	"bufio"
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"

	"mailarchive/internal/providers"
)

// scriptedServer speaks just enough IMAP over TLS to answer one UID FETCH
// with a literal that is cut off by closing the connection.
func scriptedServer(t *testing.T, announced, sent int) Server {
	t.Helper()
	cert, pool := selfSigned(t)
	trust(t, pool)
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{cert}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		r := bufio.NewReader(c)
		fmt.Fprint(c, "* OK [CAPABILITY IMAP4rev1] ready\r\n")
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			f := strings.Fields(line)
			if len(f) < 2 {
				return
			}
			tag, cmd := f[0], strings.ToUpper(f[1])
			switch {
			case cmd == "LOGIN":
				fmt.Fprintf(c, "%s OK logged in\r\n", tag)
			case cmd == "SELECT" || cmd == "EXAMINE":
				fmt.Fprintf(c, "* 1 EXISTS\r\n* OK [UIDVALIDITY 7] ok\r\n* OK [UIDNEXT 2] ok\r\n%s OK [READ-ONLY] done\r\n", tag)
			case cmd == "UID" && len(f) > 2 && strings.ToUpper(f[2]) == "FETCH":
				body := strings.Repeat("x", sent)
				fmt.Fprintf(c, "* 1 FETCH (UID 1 RFC822.SIZE %d BODY[] {%d}\r\n%s", announced, announced, body)
				return // connection drops mid-literal
			default:
				fmt.Fprintf(c, "%s OK\r\n", tag)
			}
		}
	}()
	return Server{Host: "127.0.0.1", Port: ln.Addr().(*net.TCPAddr).Port, Security: providers.SecurityTLS, Username: "u"}
}

func TestFetchBodiesDetectsTruncation(t *testing.T) {
	srv := scriptedServer(t, 1000, 400)
	ctx := context.Background()
	c, err := Connect(ctx, srv, "p")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Kill()
	if _, err := c.Examine("INBOX"); err != nil {
		t.Fatal(err)
	}
	var delivered int
	err = FetchBodies(c, []uint32{1},
		func(r io.Reader) (int64, error) { return io.Copy(io.Discard, r) },
		func(m FetchedMessage, n int64, ok bool) error {
			if ok {
				delivered++
			}
			return nil
		})
	if err == nil || delivered != 0 {
		t.Fatalf("truncated body was accepted (err=%v, delivered=%d)", err, delivered)
	}
}
