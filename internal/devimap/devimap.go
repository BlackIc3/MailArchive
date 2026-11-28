// Package devimap runs a local IMAP server with generated, realistic mail for
// tests and development mode. It can simulate provider behaviour that matters
// for the archive engine: a limit on concurrent connections and limited
// bandwidth per connection.
//
// Never used in production code paths.
package devimap

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"math/big"
	mrand "math/rand/v2"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapserver"
	"github.com/emersion/go-imap/v2/imapserver/imapmemserver"
)

// FolderSpec describes a generated folder.
type FolderSpec struct {
	Name  string
	Count int
}

// DefaultFolders resembles a long-lived personal German mailbox.
func DefaultFolders() []FolderSpec {
	f := []FolderSpec{{"INBOX", 400}, {"Gesendet", 220}, {"Entwürfe", 6}, {"Papierkorb", 40}, {"Spam", 25}, {"Archiv", 0}}
	for y := 2015; y <= 2024; y++ {
		f = append(f, FolderSpec{fmt.Sprintf("Archiv/%d", y), 50 + (y-2015)*8})
	}
	return f
}

type Options struct {
	Addr     string // default 127.0.0.1:0
	Username string
	Password string
	Folders  []FolderSpec
	Seed     uint64
	// AttachmentRatio is the share of messages with a (poorly compressible)
	// attachment; MaxAttachment caps its size. Defaults: 0.1 and 800 KiB.
	AttachmentRatio float64
	MaxAttachment   int
	// MaxConns rejects additional concurrent connections with BYE, like
	// providers do. 0 = unlimited.
	MaxConns int
	// BytesPerSec throttles server→client traffic per connection. 0 = off.
	BytesPerSec int64
	// PoisonUID makes every body FETCH that includes this UID fail (like a
	// server that chokes on one broken message). 0 = off.
	PoisonUID uint32
}

// Server is a running dev IMAP server.
type Server struct {
	Addr      string
	Port      int
	CACertPEM []byte
	Username  string
	Password  string

	mem      *imapmemserver.Server
	user     *imapmemserver.User
	srv      *imapserver.Server
	ln       *limitListener
	mu       sync.Mutex
	hashes   map[[32]byte]int // sha256 of every stored raw message → count
	messages int
	bytes    int64
}

// Start generates the mailbox and starts serving implicit TLS.
func Start(o Options) (*Server, error) {
	if o.Addr == "" {
		o.Addr = "127.0.0.1:0"
	}
	if o.Username == "" {
		o.Username = "test@dev.local"
	}
	if o.Password == "" {
		o.Password = "test"
	}
	if o.Folders == nil {
		o.Folders = DefaultFolders()
	}
	if o.AttachmentRatio == 0 {
		o.AttachmentRatio = 0.1
	}
	if o.MaxAttachment == 0 {
		o.MaxAttachment = 800 << 10
	}

	cert, caPEM, err := selfSigned()
	if err != nil {
		return nil, err
	}
	s := &Server{
		CACertPEM: caPEM, Username: o.Username, Password: o.Password,
		mem: imapmemserver.New(), user: imapmemserver.NewUser(o.Username, o.Password),
		hashes: map[[32]byte]int{},
	}
	g := newGenerator(o)
	for _, f := range o.Folders {
		if err := s.user.Create(f.Name, nil); err != nil && f.Name != "INBOX" {
			return nil, err // INBOX may already exist
		}
		for i := 0; i < f.Count; i++ {
			raw, date := g.message(f.Name)
			if err := s.appendRaw(f.Name, raw, date); err != nil {
				return nil, err
			}
		}
	}
	s.mem.AddUser(s.user)

	tlsCfg := &tls.Config{Certificates: []tls.Certificate{cert}}
	s.srv = imapserver.New(&imapserver.Options{
		NewSession: func(*imapserver.Conn) (imapserver.Session, *imapserver.GreetingData, error) {
			if o.PoisonUID != 0 {
				return &poisonSession{Session: s.mem.NewSession(), uid: imap.UID(o.PoisonUID)}, nil, nil
			}
			return s.mem.NewSession(), nil, nil
		},
		Caps:   imap.CapSet{imap.CapIMAP4rev1: {}},
		Logger: nopLogger{},
		// The listener *is* TLS, but our throttling wrapper hides the
		// *tls.Conn type the server checks for before allowing LOGIN.
		InsecureAuth: true,
	})
	inner, err := tls.Listen("tcp", o.Addr, tlsCfg)
	if err != nil {
		return nil, err
	}
	s.ln = &limitListener{Listener: inner}
	s.SetLimits(o.MaxConns, o.BytesPerSec)
	s.Addr = inner.Addr().String()
	s.Port = inner.Addr().(*net.TCPAddr).Port
	go s.srv.Serve(s.ln)
	return s, nil
}

// Append adds a message (e.g. to test incremental runs and dedup).
func (s *Server) Append(folder string, raw []byte) error {
	return s.appendRaw(folder, raw, time.Now())
}

func (s *Server) appendRaw(folder string, raw []byte, date time.Time) error {
	if _, err := s.user.Append(folder, bytes.NewReader(raw), &imap.AppendOptions{Time: date}); err != nil {
		return err
	}
	s.mu.Lock()
	s.hashes[sha256.Sum256(raw)]++
	s.messages++
	s.bytes += int64(len(raw))
	s.mu.Unlock()
	return nil
}

// Totals returns the number and total size of all messages.
func (s *Server) Totals() (messages int, bytes int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.messages, s.bytes
}

// Hashes returns the set of distinct message hashes.
func (s *Server) Hashes() map[[32]byte]int {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[[32]byte]int, len(s.hashes))
	for k, v := range s.hashes {
		out[k] = v
	}
	return out
}

// Rejected returns how many connections were refused due to MaxConns.
func (s *Server) Rejected() int64 { return s.ln.rejected.Load() }

// SetLimits changes the connection limit and bandwidth at runtime.
func (s *Server) SetLimits(maxConns int, bytesPerSec int64) {
	s.ln.max.Store(int32(maxConns))
	s.ln.rate.Store(bytesPerSec)
}

func (s *Server) Close() error { return s.srv.Close() }

// poisonSession fails body fetches that include one UID.
type poisonSession struct {
	imapserver.Session
	uid imap.UID
}

func (p *poisonSession) Fetch(w *imapserver.FetchWriter, numSet imap.NumSet, options *imap.FetchOptions) error {
	if set, ok := numSet.(imap.UIDSet); ok && len(options.BodySection) > 0 && set.Contains(p.uid) {
		return &imap.Error{Type: imap.StatusResponseTypeNo, Text: "cannot render message"}
	}
	return p.Session.Fetch(w, numSet, options)
}

// --- connection limiting / throttling ---------------------------------------

type limitListener struct {
	net.Listener
	max      atomic.Int32
	rate     atomic.Int64
	active   atomic.Int32
	rejected atomic.Int64
}

func (l *limitListener) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		if max := l.max.Load(); max > 0 && l.active.Load() >= max {
			l.rejected.Add(1)
			go func() {
				c.SetDeadline(time.Now().Add(5 * time.Second))
				c.Write([]byte("* BYE Too many simultaneous connections\r\n"))
				c.Close()
			}()
			continue
		}
		l.active.Add(1)
		return &limitConn{Conn: c, l: l}, nil
	}
}

type limitConn struct {
	net.Conn
	l    *limitListener
	once sync.Once
}

func (c *limitConn) Write(p []byte) (int, error) {
	rate := c.l.rate.Load()
	if rate <= 0 {
		return c.Conn.Write(p)
	}
	written := 0
	for len(p) > 0 {
		chunk := min(len(p), 16<<10)
		n, err := c.Conn.Write(p[:chunk])
		written += n
		if err != nil {
			return written, err
		}
		time.Sleep(time.Duration(float64(n) / float64(rate) * float64(time.Second)))
		p = p[chunk:]
	}
	return written, nil
}

func (c *limitConn) Close() error {
	c.once.Do(func() { c.l.active.Add(-1) })
	return c.Conn.Close()
}

type nopLogger struct{}

func (nopLogger) Printf(string, ...any) {}
func (nopLogger) Println(...any)        {}

// --- certificate ------------------------------------------------------------

func selfSigned() (tls.Certificate, []byte, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(time.Now().UnixNano()),
		Subject:               pkix.Name{CommonName: "MailArchive dev IMAP"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(30 * 24 * time.Hour),
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1")},
		DNSNames:              []string{"localhost"},
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	leaf, _ := x509.ParseCertificate(der)
	pemData := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}, pemData, nil
}

// --- message generator ------------------------------------------------------

type generator struct {
	o   Options
	rnd *mrand.Rand
	n   int
}

func newGenerator(o Options) *generator {
	return &generator{o: o, rnd: mrand.New(mrand.NewPCG(o.Seed, 0x6d61696c))}
}

var (
	firstNames = []string{"Anna", "Lukas", "Sophie", "Jonas", "Marie", "Felix", "Lea", "Paul", "Emma", "Ben", "Ute", "Klaus"}
	lastNames  = []string{"Müller", "Schmidt", "Schneider", "Fischer", "Weber", "Meyer", "Wagner", "Becker", "Hoffmann", "Koch"}
	domains    = []string{"gmx.de", "web.de", "t-online.de", "posteo.de", "online.de", "beispiel.de"}
	subjects   = []string{"Termin nächste Woche", "Rechnung %d", "Fotos vom Urlaub", "Re: Vereinssitzung", "Ihre Bestellung %d",
		"Kündigungsbestätigung", "Geburtstagsfeier", "Fwd: Unterlagen", "Nebenkostenabrechnung %d", "Kurze Frage",
		"Newsletter Ausgabe %d", "Einladung zum Elternabend", "Angebot Nr. %d", "Grüße aus Hamburg"}
	words = strings.Fields(`und der die das ist nicht ein eine zu den mit von auf für sich dem es im
		auch als an wie wir bitte danke Termin Woche morgen gerne Grüße liebe Unterlagen Rechnung Anhang
		Frage Antwort schon noch heute Zeit gut Ordnung Viele herzliche Rückmeldung später Projekt Verein`)
)

func (g *generator) pick(list []string) string { return list[g.rnd.IntN(len(list))] }

func (g *generator) person() (string, string) {
	fn, ln := g.pick(firstNames), g.pick(lastNames)
	addr := strings.ToLower(fmt.Sprintf("%s.%s@%s", fn, ln, g.pick(domains)))
	addr = strings.NewReplacer("ü", "ue", "ö", "oe", "ä", "ae").Replace(addr)
	return fmt.Sprintf("%s %s", fn, ln), addr
}

// message returns one RFC 822 message with CRLF line endings and its date,
// spread over the last ten years.
func (g *generator) message(folder string) ([]byte, time.Time) {
	g.n++
	date := time.Now().Add(-time.Duration(g.rnd.Int64N(int64(10 * 365 * 24 * time.Hour)))).Truncate(time.Second)
	fromName, from := g.person()
	_, to := g.person()
	if folder == "Gesendet" {
		from, fromName = g.o.Username, "Ich"
	}
	subject := g.pick(subjects)
	if strings.Contains(subject, "%d") {
		subject = fmt.Sprintf(subject, 1000+g.rnd.IntN(9000))
	}
	var body strings.Builder
	for p := 0; p < 1+g.rnd.IntN(5); p++ {
		for w := 0; w < 20+g.rnd.IntN(80); w++ {
			body.WriteString(g.pick(words))
			body.WriteByte(' ')
		}
		body.WriteString("\r\n\r\n")
	}

	var b bytes.Buffer
	fmt.Fprintf(&b, "Date: %s\r\n", date.Format(time.RFC1123Z))
	fmt.Fprintf(&b, "From: %s <%s>\r\n", mimeWord(fromName), from)
	fmt.Fprintf(&b, "To: <%s>\r\n", to)
	fmt.Fprintf(&b, "Subject: %s\r\n", mimeWord(subject))
	fmt.Fprintf(&b, "Message-ID: <%d.%d@dev.local>\r\n", g.n, date.Unix())
	b.WriteString("MIME-Version: 1.0\r\n")

	if g.rnd.Float64() >= g.o.AttachmentRatio {
		b.WriteString("Content-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: 8bit\r\n\r\n")
		b.WriteString(body.String())
		return b.Bytes(), date
	}

	boundary := fmt.Sprintf("b%016x", g.rnd.Uint64())
	fmt.Fprintf(&b, "Content-Type: multipart/mixed; boundary=%q\r\n\r\n", boundary)
	fmt.Fprintf(&b, "--%s\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: 8bit\r\n\r\n%s\r\n", boundary, body.String())
	size := 10<<10 + g.rnd.IntN(g.o.MaxAttachment)
	att := make([]byte, size)
	for i := range att { // incompressible, like real PDFs/JPEGs
		att[i] = byte(g.rnd.Uint32())
	}
	name := []string{"Rechnung.pdf", "Foto.jpg", "Vertrag.pdf", "Scan.pdf", "Bild.png"}[g.rnd.IntN(5)]
	fmt.Fprintf(&b, "--%s\r\nContent-Type: application/octet-stream; name=%q\r\nContent-Disposition: attachment; filename=%q\r\nContent-Transfer-Encoding: base64\r\n\r\n", boundary, name, name)
	enc := base64.StdEncoding.EncodeToString(att)
	for len(enc) > 76 {
		b.WriteString(enc[:76])
		b.WriteString("\r\n")
		enc = enc[76:]
	}
	b.WriteString(enc)
	fmt.Fprintf(&b, "\r\n--%s--\r\n", boundary)
	return b.Bytes(), date
}

// mimeWord encodes non-ASCII header text as an RFC 2047 encoded word.
func mimeWord(s string) string {
	for _, r := range s {
		if r > 127 {
			return "=?utf-8?b?" + base64.StdEncoding.EncodeToString([]byte(s)) + "?="
		}
	}
	return s
}
