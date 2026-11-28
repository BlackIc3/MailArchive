package imapx

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"fmt"
	"io"
	"math/big"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapserver"
	"github.com/emersion/go-imap/v2/imapserver/imapmemserver"

	"mailarchive/internal/providers"
)

// testServer starts an in-memory IMAP server with a self-signed certificate.
// implicitTLS selects port-993 style TLS; otherwise STARTTLS is offered.
func testServer(t *testing.T, implicitTLS bool) (Server, *x509.CertPool, map[string][]int) {
	t.Helper()
	cert, pool := selfSigned(t)
	tlsCfg := &tls.Config{Certificates: []tls.Certificate{cert}}

	mem := imapmemserver.New()
	user := imapmemserver.NewUser("max@example.org", "geheim")
	sizes := map[string][]int{}
	add := func(mbox string, n int) {
		_ = user.Create(mbox, nil) // INBOX already exists
		for i := 0; i < n; i++ {
			raw := []byte(fmt.Sprintf("From: a@example.org\r\nTo: max@example.org\r\nSubject: Test %d in %s\r\n\r\nHallo Welt %d\r\n", i, mbox, i))
			if _, err := user.Append(mbox, bytes.NewReader(raw), &imap.AppendOptions{}); err != nil {
				t.Fatal(err)
			}
			sizes[mbox] = append(sizes[mbox], len(raw))
		}
	}
	add("INBOX", 3)
	add("Archiv", 0)
	add("Archiv/2015", 2)
	mem.AddUser(user)

	srv := imapserver.New(&imapserver.Options{
		NewSession: func(*imapserver.Conn) (imapserver.Session, *imapserver.GreetingData, error) {
			return mem.NewSession(), nil, nil
		},
		Caps:      imap.CapSet{imap.CapIMAP4rev1: {}},
		TLSConfig: tlsCfg,
		Logger:    nopLogger{},
	})
	var (
		ln  net.Listener
		err error
	)
	if implicitTLS {
		ln, err = tls.Listen("tcp", "127.0.0.1:0", tlsCfg)
	} else {
		ln, err = net.Listen("tcp", "127.0.0.1:0")
	}
	if err != nil {
		t.Fatal(err)
	}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })

	sec := providers.SecurityTLS
	if !implicitTLS {
		sec = providers.SecurityStartTLS
	}
	port := ln.Addr().(*net.TCPAddr).Port
	return Server{Host: "127.0.0.1", Port: port, Security: sec, Username: "max@example.org"}, pool, sizes
}

type nopLogger struct{}

func (nopLogger) Printf(string, ...any) {}
func (nopLogger) Println(...any)        {}

func selfSigned(t *testing.T) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "test"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1")},
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	leaf, _ := x509.ParseCertificate(der)
	pool := x509.NewCertPool()
	pool.AddCert(leaf)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}, pool
}

func trust(t *testing.T, pool *x509.CertPool) {
	extraRootCAs = pool
	t.Cleanup(func() { extraRootCAs = nil })
}

func TestDiscover(t *testing.T) {
	for _, implicit := range []bool{true, false} {
		t.Run(fmt.Sprintf("implicitTLS=%v", implicit), func(t *testing.T) {
			srv, pool, sizes := testServer(t, implicit)
			trust(t, pool)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()

			c, err := Connect(ctx, srv, "geheim")
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()

			var last DiscoverProgress
			folders, refs, err := c.Discover(ctx, func(p DiscoverProgress) { last = p })
			if err != nil {
				t.Fatal(err)
			}
			got := map[string]Folder{}
			for _, f := range folders {
				got[f.Name] = f
			}
			for name, sz := range sizes {
				f, ok := got[name]
				if !ok {
					t.Fatalf("folder %q missing in %+v", name, folders)
				}
				var want int64
				for _, s := range sz {
					want += int64(s)
				}
				if f.Messages != int64(len(sz)) || f.Bytes != want {
					t.Errorf("%s: got %d msgs/%d bytes, want %d/%d", name, f.Messages, f.Bytes, len(sz), want)
				}
				if f.UIDValidity == 0 {
					t.Errorf("%s: UIDVALIDITY not set", name)
				}
			}
			if got["INBOX"].SpecialUse != `\Inbox` || got["Archiv/2015"].Delimiter != "/" {
				t.Errorf("unexpected folder metadata: %+v", got)
			}
			if len(refs["INBOX"]) != 3 || len(refs["Archiv/2015"]) != 2 {
				t.Errorf("UID lists wrong: %v", refs)
			}
			if last.Messages != 5 || last.FoldersDone != last.FoldersTotal {
				t.Errorf("final progress wrong: %+v", last)
			}
		})
	}
}

func TestConnectErrors(t *testing.T) {
	srv, pool, _ := testServer(t, true)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Untrusted self-signed certificate.
	if _, err := Connect(ctx, srv, "geheim"); Classify(err).Code != CodeCertificate {
		t.Errorf("untrusted cert: got %v", err)
	}

	trust(t, pool)
	if _, err := Connect(ctx, srv, "falsch"); Classify(err).Code != CodeAuth {
		t.Errorf("wrong password: got %v", err)
	}

	// Nothing listens on this port.
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	closed := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	bad := srv
	bad.Port = closed
	if _, err := Connect(ctx, bad, "geheim"); Classify(err).Code != CodeConnect {
		t.Errorf("closed port: got %v", err)
	}

	if _, err := Connect(ctx, Server{Host: "x", Port: 993, Security: "plain", Username: "u"}, "p"); Classify(err).Code != CodeInvalidSettings {
		t.Errorf("plain security must be rejected: got %v", err)
	}
}

func TestFetchBodies(t *testing.T) {
	srv, pool, sizes := testServer(t, true)
	trust(t, pool)
	ctx := context.Background()
	c, err := Connect(ctx, srv, "geheim")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	f := Folder{Name: "INBOX"}
	var refs []MessageRef
	if err := c.ScanFolder(ctx, &f, func(r []MessageRef) { refs = append(refs, r...) }); err != nil {
		t.Fatal(err)
	}
	if len(refs) != len(sizes["INBOX"]) {
		t.Fatalf("refs: %v", refs)
	}
	uids := []uint32{refs[0].UID, refs[2].UID, 9999} // 9999 doesn't exist
	got := map[uint32]string{}
	err = FetchBodies(c, uids,
		func(r io.Reader) (string, error) { b, err := io.ReadAll(r); return string(b), err },
		func(m FetchedMessage, body string, ok bool) error {
			if !ok || int64(len(body)) != m.Size || m.InternalDate.IsZero() {
				t.Errorf("bad message %+v (body %d bytes, ok=%v)", m, len(body), ok)
			}
			got[m.UID] = body
			return nil
		})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || !strings.Contains(got[refs[2].UID], "Subject: Test 2 in INBOX") {
		t.Fatalf("unexpected bodies: %v", got)
	}

	// BODY.PEEK must not mark messages as read.
	var seen int
	err = FetchBodies(c, uids, func(r io.Reader) (struct{}, error) { _, err := io.Copy(io.Discard, r); return struct{}{}, err },
		func(m FetchedMessage, _ struct{}, _ bool) error {
			for _, fl := range m.Flags {
				if fl == string(imap.FlagSeen) {
					seen++
				}
			}
			return nil
		})
	if err != nil || seen != 0 {
		t.Fatalf("messages marked as seen: %d (%v)", seen, err)
	}
}
