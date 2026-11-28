// Package imapx wraps go-imap with connection setup, error classification and
// read-only mailbox discovery. Nothing in here modifies the server: mailboxes
// are opened with EXAMINE and messages are only ever fetched with BODY.PEEK.
package imapx

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"

	"mailarchive/internal/providers"
)

// Server holds the connection settings of an account.
type Server struct {
	Host     string             `json:"host"`
	Port     int                `json:"port"`
	Security providers.Security `json:"security"`
	Username string             `json:"username"`
}

func (s Server) addr() string { return net.JoinHostPort(s.Host, strconv.Itoa(s.Port)) }

// Validate checks the settings for obvious mistakes.
func (s Server) Validate() error {
	if strings.TrimSpace(s.Host) == "" {
		return &Error{Code: CodeInvalidSettings, Detail: "host is empty"}
	}
	if s.Port <= 0 || s.Port > 65535 {
		return &Error{Code: CodeInvalidSettings, Detail: "invalid port"}
	}
	if s.Security != providers.SecurityTLS && s.Security != providers.SecurityStartTLS {
		return &Error{Code: CodeInvalidSettings, Detail: "invalid security"}
	}
	if strings.TrimSpace(s.Username) == "" {
		return &Error{Code: CodeInvalidSettings, Detail: "username is empty"}
	}
	return nil
}

// Error codes are stable identifiers the UI translates.
const (
	CodeInvalidSettings = "invalid_settings"
	CodeDNS             = "dns_failed"
	CodeConnect         = "connect_failed"
	CodeTimeout         = "timeout"
	CodeTLS             = "tls_failed"
	CodeCertificate     = "certificate_invalid"
	CodeAuth            = "auth_failed"
	CodeThrottled       = "throttled"
	CodeServer          = "server_error"
	CodeCanceled        = "canceled"
)

// Error is a classified IMAP/network error.
type Error struct {
	Code   string `json:"code"`
	Detail string `json:"detail"`
	Err    error  `json:"-"`
}

func (e *Error) Error() string {
	if e.Detail != "" {
		return e.Code + ": " + e.Detail
	}
	return e.Code
}

func (e *Error) Unwrap() error { return e.Err }

// Classify turns any error into an *Error with a stable code.
func Classify(err error) *Error {
	if err == nil {
		return nil
	}
	var ie *Error
	if errors.As(err, &ie) {
		return ie
	}
	e := &Error{Detail: err.Error(), Err: err}
	var (
		dnsErr  *net.DNSError
		certErr *tls.CertificateVerificationError
		unkAuth x509.UnknownAuthorityError
		hostErr x509.HostnameError
		invErr  x509.CertificateInvalidError
		recErr  tls.RecordHeaderError
		imapErr *imap.Error
		netErr  net.Error
		opErr   *net.OpError
	)
	switch {
	case errors.Is(err, context.Canceled):
		e.Code = CodeCanceled
	case errors.As(err, &dnsErr):
		e.Code = CodeDNS
	case errors.As(err, &certErr), errors.As(err, &unkAuth), errors.As(err, &hostErr), errors.As(err, &invErr):
		e.Code = CodeCertificate
	case errors.As(err, &recErr):
		e.Code = CodeTLS
	case errors.As(err, &imapErr):
		switch {
		case imapErr.Code == imap.ResponseCodeAuthenticationFailed,
			imapErr.Code == imap.ResponseCodeAuthorizationFailed:
			e.Code = CodeAuth
		case imapErr.Code == imap.ResponseCodeLimit, imapErr.Code == imap.ResponseCodeUnavailable:
			e.Code = CodeThrottled
		default:
			e.Code = CodeServer
		}
		if imapErr.Text != "" {
			e.Detail = imapErr.Text
		}
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &netErr) && netErr.Timeout():
		e.Code = CodeTimeout
	case errors.As(err, &opErr):
		e.Code = CodeConnect
	case strings.Contains(err.Error(), "tls:"):
		e.Code = CodeTLS
	default:
		e.Code = CodeServer
	}
	return e
}

// ErrIncompleteScan means the server didn't list every message of a folder.
var ErrIncompleteScan = errors.New("incomplete folder listing")

// ErrTruncated means a message body ended before its announced size.
var ErrTruncated = errors.New("message truncated")

type countingReader struct {
	r io.Reader
	n int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

// extraRootCAs, when set, replaces the system roots: tests and the dev-mode
// test server use it to trust a self-signed certificate. nil (production)
// means the system roots are used.
var extraRootCAs *x509.CertPool

// TrustExtraCA adds PEM certificates to the trusted roots (on top of the
// system roots). Only used in development mode.
func TrustExtraCA(pemData []byte) error {
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	if !pool.AppendCertsFromPEM(pemData) {
		return errors.New("no certificates found in PEM data")
	}
	extraRootCAs = pool
	return nil
}

// Connect dials the server, upgrades to TLS and logs in. The returned client
// must be closed with Close (which also logs out).
func Connect(ctx context.Context, s Server, password string) (*Client, error) {
	if err := s.Validate(); err != nil {
		return nil, err
	}
	// Dial, TLS and login must finish in bounded time; a server that accepts
	// the connection and then stalls must not hang the caller.
	ctx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()
	opts := &imapclient.Options{
		TLSConfig: &tls.Config{ServerName: s.Host, MinVersion: tls.VersionTLS12, RootCAs: extraRootCAs},
		Dialer:    &net.Dialer{Timeout: 20 * time.Second, KeepAlive: 30 * time.Second},
	}

	type result struct {
		c   *imapclient.Client
		err error
	}
	ch := make(chan result, 1)
	go func() {
		var (
			c   *imapclient.Client
			err error
		)
		switch s.Security {
		case providers.SecurityStartTLS:
			c, err = imapclient.DialStartTLS(s.addr(), opts)
		default:
			c, err = imapclient.DialTLS(s.addr(), opts)
		}
		if err != nil {
			ch <- result{nil, err}
			return
		}
		if err := c.Login(s.Username, password).Wait(); err != nil {
			c.Close()
			var ie *imap.Error
			if errors.As(err, &ie) && ie.Type == imap.StatusResponseTypeNo {
				// Many servers reply with a plain "NO" without a response code
				// on bad credentials. Treat any NO on LOGIN as auth failure.
				ch <- result{nil, &Error{Code: CodeAuth, Detail: ie.Text, Err: err}}
				return
			}
			ch <- result{nil, err}
			return
		}
		ch <- result{c, nil}
	}()

	select {
	case r := <-ch:
		if r.err != nil {
			return nil, Classify(r.err)
		}
		return &Client{c: r.c}, nil
	case <-ctx.Done():
		go func() { // don't leak the connection if it completes late
			if r := <-ch; r.c != nil {
				r.c.Close()
			}
		}()
		return nil, Classify(ctx.Err())
	}
}

const connectTimeout = 60 * time.Second

// Client is a logged-in IMAP connection.
type Client struct {
	c *imapclient.Client
}

// Raw exposes the underlying client for the archive engine.
func (c *Client) Raw() *imapclient.Client { return c.c }

// Close logs out (best effort, bounded) and closes the connection.
func (c *Client) Close() {
	done := make(chan struct{})
	go func() {
		_ = c.c.Logout().Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
	}
	_ = c.c.Close()
}

// Folder is the result of discovering one mailbox.
type Folder struct {
	Name        string `json:"name"`
	Delimiter   string `json:"delimiter"`
	SpecialUse  string `json:"specialUse,omitempty"`
	Selectable  bool   `json:"selectable"`
	UIDValidity uint32 `json:"uidValidity"`
	UIDNext     uint32 `json:"uidNext"`
	Messages    int64  `json:"messages"`
	Bytes       int64  `json:"bytes"`
	Error       string `json:"error,omitempty"`
}

// DiscoverProgress is reported while discovery runs.
type DiscoverProgress struct {
	FoldersTotal int
	FoldersDone  int
	Current      string
	Messages     int64
	Bytes        int64
}

var specialUseAttrs = []imap.MailboxAttr{
	imap.MailboxAttrAll, imap.MailboxAttrArchive, imap.MailboxAttrDrafts,
	imap.MailboxAttrFlagged, imap.MailboxAttrJunk, imap.MailboxAttrSent,
	imap.MailboxAttrTrash, imap.MailboxAttrImportant,
}

// Discover lists all mailboxes and determines exact message counts and total
// sizes (sum of RFC822.SIZE). It is read-only.
func (c *Client) Discover(ctx context.Context, progress func(DiscoverProgress)) ([]Folder, map[string][]MessageRef, error) {
	folders, err := c.ListFolders(ctx)
	if err != nil {
		return nil, nil, err
	}
	refs := map[string][]MessageRef{}

	p := DiscoverProgress{}
	for _, f := range folders {
		if f.Selectable {
			p.FoldersTotal++
		}
	}
	report := func() {
		if progress != nil {
			progress(p)
		}
	}
	report()

	for i := range folders {
		f := &folders[i]
		if !f.Selectable {
			continue
		}
		if err := ctx.Err(); err != nil {
			return nil, nil, Classify(err)
		}
		p.Current = f.Name
		report()
		err := c.ScanFolder(ctx, f, func(chunk []MessageRef) {
			refs[f.Name] = append(refs[f.Name], chunk...)
			for _, r := range chunk {
				p.Messages++
				p.Bytes += r.Size
			}
			report()
		})
		if err != nil {
			ce := Classify(err)
			if ce.Code == CodeCanceled || ce.Code == CodeTimeout || c.Closed() {
				return nil, nil, ce
			}
			delete(refs, f.Name)
			// Folder-level problems (e.g. a broken shared folder) shouldn't
			// abort the whole discovery.
			f.Error = ce.Error()
		}
		if _, ok := refs[f.Name]; !ok && f.Error == "" {
			refs[f.Name] = nil // scanned, empty
		}
		p.FoldersDone++
		report()
	}
	return folders, refs, nil
}

// ListFolders lists all mailboxes with their attributes (no counts).
func (c *Client) ListFolders(ctx context.Context) ([]Folder, error) {
	listOpts := &imap.ListOptions{}
	if c.c.Caps().Has(imap.CapSpecialUse) {
		listOpts.ReturnSpecialUse = true
	}
	list, err := c.c.List("", "*", listOpts).Collect()
	if err != nil {
		return nil, Classify(err)
	}

	folders := make([]Folder, 0, len(list))
	for _, l := range list {
		f := Folder{Name: l.Mailbox, Selectable: true}
		if l.Delim != 0 {
			f.Delimiter = string(l.Delim)
		}
		for _, a := range l.Attrs {
			if a == imap.MailboxAttrNoSelect || a == imap.MailboxAttrNonExistent {
				f.Selectable = false
			}
			for _, su := range specialUseAttrs {
				if strings.EqualFold(string(a), string(su)) {
					f.SpecialUse = string(su)
				}
			}
		}
		if strings.EqualFold(f.Name, "INBOX") && f.SpecialUse == "" {
			f.SpecialUse = "\\Inbox"
		}
		folders = append(folders, f)
	}

	return folders, nil
}

// Closed reports whether the connection is gone.
func (c *Client) Closed() bool {
	select {
	case <-c.c.Closed():
		return true
	default:
		return false
	}
}

// Watch kills the connection when ctx ends or when touch hasn't been called
// for longer than timeout – blocking IMAP calls then return an error instead
// of hanging forever. Call stop when done.
func (c *Client) Watch(ctx context.Context, timeout time.Duration) (touch func(), stop func()) {
	var last atomic.Int64
	last.Store(time.Now().UnixNano())
	done := make(chan struct{})
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		t := time.NewTicker(time.Second)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-ctx.Done():
				c.Kill()
				return
			case <-t.C:
				if time.Since(time.Unix(0, last.Load())) > timeout {
					slog.Warn("imap: connection stalled, closing it", "after", timeout)
					c.Kill()
					return
				}
			}
		}
	}()
	return func() { last.Store(time.Now().UnixNano()) }, func() { close(done); <-finished }
}

// Kill closes the connection immediately without logging out. Used to abort
// a hanging command (watchdog, cancellation).
func (c *Client) Kill() { _ = c.c.Close() }

// MessageRef is a message's UID and size, as listed by ScanFolder.
type MessageRef struct {
	UID  uint32
	Size int64
}

// ScanFolder EXAMINEs the folder (read-only), fills UIDValidity, UIDNext,
// Messages and Bytes, and reports UIDs and sizes in chunks.
func (c *Client) ScanFolder(ctx context.Context, f *Folder, chunkFn func([]MessageRef)) error {
	sel, err := c.c.Select(f.Name, &imap.SelectOptions{ReadOnly: true}).Wait()
	if err != nil {
		return err
	}
	f.UIDValidity = sel.UIDValidity
	f.UIDNext = uint32(sel.UIDNext)
	f.Messages, f.Bytes = 0, 0
	if sel.NumMessages == 0 {
		return nil
	}

	// Fetch in chunks of sequence numbers so progress updates flow and
	// cancellation is honoured on huge folders.
	const chunk = 5000
	for start := uint32(1); start <= sel.NumMessages; start += chunk {
		if err := ctx.Err(); err != nil {
			return err
		}
		stop := min(start+chunk-1, sel.NumMessages)
		var set imap.SeqSet
		set.AddRange(start, stop)
		bySeq := make(map[uint32]MessageRef, stop-start+1)
		if err := c.listRefs(set, start, stop, bySeq); err != nil {
			return err
		}
		// A flag-only update that arrives before a message's own response
		// can take its place in the library; ask again for what's missing.
		if want := int(stop - start + 1); len(bySeq) != want {
			var missing imap.SeqSet
			for seq := start; seq <= stop; seq++ {
				if _, ok := bySeq[seq]; !ok {
					missing.AddNum(seq)
				}
			}
			if err := c.listRefs(missing, start, stop, bySeq); err != nil {
				return err
			}
		}
		// Every message the folder announced must be accounted for – a
		// misbehaving server (or messages expunged meanwhile) must never
		// make mail silently disappear from the plan. Retried next run.
		if want := int(stop - start + 1); len(bySeq) != want {
			return fmt.Errorf("%w: %s: server listed %d of %d messages", ErrIncompleteScan, f.Name, len(bySeq), want)
		}
		refs := make([]MessageRef, 0, len(bySeq))
		for seq := start; seq <= stop; seq++ {
			refs = append(refs, bySeq[seq])
		}
		for _, r := range refs {
			f.Messages++
			f.Bytes += r.Size
		}
		if chunkFn != nil {
			chunkFn(refs)
		}
	}
	return nil
}

// listRefs fetches UID and size for set and records one entry per sequence
// number in [start, stop]. Responses without a UID (e.g. an unsolicited flag
// update) are ignored.
func (c *Client) listRefs(set imap.SeqSet, start, stop uint32, bySeq map[uint32]MessageRef) error {
	cmd := c.c.Fetch(set, &imap.FetchOptions{UID: true, RFC822Size: true})
	for {
		msg := cmd.Next()
		if msg == nil {
			break
		}
		var ref MessageRef
		for {
			item := msg.Next()
			if item == nil {
				break
			}
			switch it := item.(type) {
			case imapclient.FetchItemDataUID:
				ref.UID = uint32(it.UID)
			case imapclient.FetchItemDataRFC822Size:
				ref.Size = it.Size
			}
		}
		if ref.UID != 0 && msg.SeqNum >= start && msg.SeqNum <= stop {
			bySeq[msg.SeqNum] = ref
		}
	}
	return cmd.Close()
}

// Examine opens a folder read-only and returns its UIDVALIDITY.
func (c *Client) Examine(name string) (uidValidity uint32, err error) {
	sel, err := c.c.Select(name, &imap.SelectOptions{ReadOnly: true}).Wait()
	if err != nil {
		return 0, err
	}
	return sel.UIDValidity, nil
}

// FetchedMessage is the metadata of a fetched message.
type FetchedMessage struct {
	UID          uint32
	InternalDate time.Time
	Flags        []string
	Size         int64
}

// FetchBodies fetches the full raw messages for uids in the currently
// examined folder using BODY.PEEK[] (never sets \Seen). For every message,
// consume is called with the streaming body, then done with the metadata and
// consume's result. The server may send items in any order, so the metadata
// is only complete in done. hasBody is false for FETCH responses without a
// body (e.g. unsolicited flag updates). consume must read the body to the
// end; a body shorter than announced (connection lost) is an ErrTruncated
// error, never a delivered message. UIDs the server doesn't return are
// simply absent; the caller decides what that means.
func FetchBodies[T any](c *Client, uids []uint32, consume func(io.Reader) (T, error), done func(FetchedMessage, T, bool) error) error {
	set := imap.UIDSetNum()
	for _, u := range uids {
		set.AddNum(imap.UID(u))
	}
	cmd := c.c.Fetch(set, &imap.FetchOptions{
		UID: true, Flags: true, InternalDate: true, RFC822Size: true,
		BodySection: []*imap.FetchItemBodySection{{Peek: true}},
	})
	var firstErr error
	for {
		msg := cmd.Next()
		if msg == nil {
			break
		}
		var (
			meta    FetchedMessage
			result  T
			hasBody bool
		)
		for {
			item := msg.Next()
			if item == nil {
				break
			}
			switch it := item.(type) {
			case imapclient.FetchItemDataUID:
				meta.UID = uint32(it.UID)
			case imapclient.FetchItemDataFlags:
				for _, f := range it.Flags {
					meta.Flags = append(meta.Flags, string(f))
				}
			case imapclient.FetchItemDataInternalDate:
				meta.InternalDate = it.Time
			case imapclient.FetchItemDataRFC822Size:
				meta.Size = it.Size
			case imapclient.FetchItemDataBodySection:
				if it.Literal == nil {
					continue
				}
				// If the connection ends mid-literal, the library's reader
				// reports a normal EOF. Compare against the announced size
				// so a truncated message is never mistaken for a complete one.
				cr := &countingReader{r: it.Literal}
				r, err := consume(cr)
				if err == nil && cr.n != it.Literal.Size() {
					err = fmt.Errorf("%w: received %d of %d bytes", ErrTruncated, cr.n, it.Literal.Size())
				}
				if err != nil {
					cmd.Close()
					return err
				}
				result, hasBody = r, true
			}
		}
		if meta.UID == 0 {
			continue // unsolicited FETCH (e.g. flag change) without UID
		}
		if err := done(meta, result, hasBody); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if err := cmd.Close(); err != nil {
		return err
	}
	return firstErr
}

// Describe returns a short human-readable summary for logs.
func (s Server) Describe() string {
	return fmt.Sprintf("%s@%s (%s)", s.Username, s.addr(), s.Security)
}
