package imapx

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"strings"
	"testing"

	"mailarchive/internal/providers"
)

// fakeServer answers LOGIN/EXAMINE and replies to FETCH with the given raw
// response lines (followed by OK).
func fakeServer(t *testing.T, exists int, fetchReply string, retryReply ...string) Server {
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
			switch cmd {
			case "LOGIN":
				fmt.Fprintf(c, "%s OK\r\n", tag)
			case "SELECT", "EXAMINE":
				fmt.Fprintf(c, "* %d EXISTS\r\n* OK [UIDVALIDITY 7] ok\r\n%s OK [READ-ONLY] done\r\n", exists, tag)
			case "FETCH":
				fmt.Fprintf(c, "%s%s OK done\r\n", fetchReply, tag)
				if len(retryReply) > 0 {
					fetchReply = retryReply[0] // what a repeated request returns
				}
			case "LOGOUT":
				fmt.Fprintf(c, "* BYE\r\n%s OK\r\n", tag)
				return
			default:
				fmt.Fprintf(c, "%s OK\r\n", tag)
			}
		}
	}()
	return Server{Host: "127.0.0.1", Port: ln.Addr().(*net.TCPAddr).Port, Security: providers.SecurityTLS, Username: "u"}
}

// A server that lists fewer messages than the
// folder holds (or omits UIDs) must produce a scan error, never a shorter
// plan that looks complete.
func TestScanRejectsIncompleteListing(t *testing.T) {
	for name, reply := range map[string]string{
		"missing": "* 1 FETCH (UID 10 RFC822.SIZE 100)\r\n* 3 FETCH (UID 12 RFC822.SIZE 100)\r\n",
		"no uid":  "* 1 FETCH (UID 10 RFC822.SIZE 100)\r\n* 2 FETCH (RFC822.SIZE 100)\r\n* 3 FETCH (UID 12 RFC822.SIZE 100)\r\n",
		// The library takes the flag-only update as message 2's response;
		// the scan asks again for the missing one and completes.
		"unsolicit": "* 1 FETCH (UID 10 RFC822.SIZE 100)\r\n* 2 FETCH (FLAGS (\\Seen))\r\n* 2 FETCH (UID 11 RFC822.SIZE 100)\r\n* 3 FETCH (UID 12 RFC822.SIZE 100)\r\n",
	} {
		t.Run(name, func(t *testing.T) {
			retry := reply
			if name == "unsolicit" {
				retry = "* 2 FETCH (UID 11 RFC822.SIZE 100)\r\n"
			}
			srv := fakeServer(t, 3, reply, retry)
			c, err := Connect(context.Background(), srv, "p")
			if err != nil {
				t.Fatal(err)
			}
			defer c.Kill()
			f := Folder{Name: "INBOX"}
			err = c.ScanFolder(context.Background(), &f, nil)
			if name == "unsolicit" {
				if err != nil || f.Messages != 3 {
					t.Fatalf("a flag-only update must not break the scan: %v %+v", err, f)
				}
				return
			}
			if !errors.Is(err, ErrIncompleteScan) {
				t.Fatalf("expected ErrIncompleteScan, got %v (messages=%d)", err, f.Messages)
			}
		})
	}
}
