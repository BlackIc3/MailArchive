package index

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"mime"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/emersion/go-message"
	_ "github.com/emersion/go-message/charset" // ISO-8859-x, Windows-125x, … for headers and text
	"github.com/emersion/go-message/mail"
	"github.com/emersion/go-message/textproto"
)

// Limits protect against hostile or broken mails.
const (
	maxDepth    = 20
	maxParts    = 2000
	maxTextLen  = 2 << 20 // characters of body text kept for display/index
	maxHTMLLen  = 8 << 20
	snippetLen  = 220
	maxAddrList = 500
)

// Address is a parsed mailbox.
type Address struct {
	Name string `json:"name,omitempty"`
	Addr string `json:"addr"`
}

// Part is a leaf of the MIME tree. Index is its 1-based position in a
// depth-first walk – stable for a given message, used to fetch it again.
type Part struct {
	Index       int    `json:"index"`
	ContentType string `json:"contentType"`
	Filename    string `json:"filename,omitempty"`
	ContentID   string `json:"contentId,omitempty"`
	Size        int64  `json:"size"`
	Attachment  bool   `json:"attachment"` // listed as attachment
	Inline      bool   `json:"inline"`     // embedded in the HTML body (cid:)
	body        bool   // used as the message body
}

// Parsed is a message prepared for indexing or display.
type Parsed struct {
	Subject   string    `json:"subject"`
	Date      time.Time `json:"date"`
	From      []Address `json:"from"`
	To        []Address `json:"to"`
	Cc        []Address `json:"cc"`
	Bcc       []Address `json:"bcc,omitempty"`
	ReplyTo   []Address `json:"replyTo,omitempty"`
	MessageID string    `json:"messageId,omitempty"`
	InReplyTo string    `json:"inReplyTo,omitempty"`
	Text      string    `json:"text"`      // plain-text body (from HTML if there is no text part)
	HTML      string    `json:"-"`         // raw HTML body, if any
	TextOnly  bool      `json:"textOnly"`  // no HTML body
	Parts     []Part    `json:"parts"`     // all leaves
	Truncated bool      `json:"truncated"` // body text was cut at maxTextLen
	Problems  []string  `json:"problems,omitempty"`
}

// Attachments returns the parts listed as attachments.
func (p *Parsed) Attachments() []Part {
	var out []Part
	for _, pt := range p.Parts {
		if pt.Attachment {
			out = append(out, pt)
		}
	}
	return out
}

// Snippet returns the beginning of the body text on one line.
func (p *Parsed) Snippet() string {
	s := strings.Join(strings.Fields(firstChars(p.Text, snippetLen*3)), " ")
	return firstChars(s, snippetLen)
}

// Parse reads headers, body text and the part structure. It never fails on
// malformed content: whatever can be read is returned and problems are
// listed. A panic inside the MIME libraries is turned into an error.
func Parse(raw []byte) (p *Parsed, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("parser crashed on this message: %v", r)
		}
	}()
	br := bufio.NewReader(bytes.NewReader(raw))
	th, herr := textproto.ReadHeader(br)
	p = &Parsed{}
	if herr != nil {
		p.Problems = append(p.Problems, "header: "+herr.Error())
	}
	parseHeader(p, th)

	var texts []string
	textLen := 0
	count := 0
	werr := walk(br, th, 0, &count, func(idx int, h textproto.Header, body io.Reader) error {
		pt := describe(idx, h)
		mt := pt.ContentType
		isBodyCandidate := !pt.Attachment && (mt == "text/plain" || mt == "text/html")
		if isBodyCandidate && (mt == "text/plain" || p.HTML == "") {
			data, n, rerr := readText(h, body, maxHTMLLen)
			pt.Size = n
			if rerr != nil {
				p.Problems = append(p.Problems, fmt.Sprintf("part %d: %v", idx, rerr))
			}
			if mt == "text/plain" {
				if textLen < maxTextLen {
					texts = append(texts, data)
					textLen += len(data)
				} else {
					p.Truncated = true
				}
			} else {
				p.HTML = data
			}
			pt.body = true
		} else {
			n, rerr := io.Copy(io.Discard, transferDecoded(h, body))
			pt.Size = n
			if rerr != nil {
				p.Problems = append(p.Problems, fmt.Sprintf("part %d: %v", idx, rerr))
			}
		}
		p.Parts = append(p.Parts, pt)
		return nil
	})
	if werr != nil {
		p.Problems = append(p.Problems, werr.Error())
	}

	// Inline images (cid:) that the HTML really uses are part of the body;
	// everything else that isn't a body text is an attachment.
	for i := range p.Parts {
		pt := &p.Parts[i]
		if pt.body {
			continue
		}
		if pt.ContentID != "" && p.HTML != "" && strings.Contains(p.HTML, "cid:"+pt.ContentID) {
			pt.Inline, pt.Attachment = true, false
		} else {
			pt.Attachment = true
		}
	}

	p.Text = strings.Join(texts, "\n\n")
	if p.Text == "" && p.HTML != "" {
		p.Text = HTMLToText(p.HTML)
	}
	p.TextOnly = p.HTML == ""
	if len(p.Text) > maxTextLen {
		p.Text = firstChars(p.Text, maxTextLen)
		p.Truncated = true
	}
	return p, nil
}

func parseHeader(p *Parsed, th textproto.Header) {
	h := mail.Header{Header: message.Header{Header: th}}
	if s, err := h.Subject(); err == nil {
		p.Subject = s
	} else {
		p.Subject = th.Get("Subject")
	}
	if d, err := h.Date(); err == nil {
		p.Date = d
	}
	p.From = addresses(h, "From")
	p.To = addresses(h, "To")
	p.Cc = addresses(h, "Cc")
	p.Bcc = addresses(h, "Bcc")
	p.ReplyTo = addresses(h, "Reply-To")
	if id, err := h.MessageID(); err == nil {
		p.MessageID = id
	}
	if ids, err := h.MsgIDList("In-Reply-To"); err == nil && len(ids) > 0 {
		p.InReplyTo = ids[0]
	}
}

// addresses parses an address header leniently: if the list is malformed,
// the raw text is kept as a single "address" so nothing disappears.
func addresses(h mail.Header, key string) []Address {
	list, err := h.AddressList(key)
	if err != nil || len(list) == 0 {
		raw := strings.TrimSpace(h.Get(key))
		if raw == "" {
			return nil
		}
		if dec, derr := (&mime.WordDecoder{}).DecodeHeader(raw); derr == nil {
			raw = dec
		}
		return []Address{{Addr: strings.ToLower(raw)}}
	}
	out := make([]Address, 0, min(len(list), maxAddrList))
	for _, a := range list[:min(len(list), maxAddrList)] {
		out = append(out, Address{Name: a.Name, Addr: strings.ToLower(a.Address)})
	}
	return out
}

// walk visits every leaf part depth-first. Nested messages (message/rfc822)
// are leaves (shown as attachment).
func walk(r io.Reader, h textproto.Header, depth int, count *int, visit func(int, textproto.Header, io.Reader) error) error {
	mh := message.Header{Header: h}
	mt, params, _ := mh.ContentType()
	if strings.HasPrefix(mt, "multipart/") && params["boundary"] != "" && depth < maxDepth {
		mr := textproto.NewMultipartReader(r, params["boundary"])
		for {
			part, err := mr.NextPart()
			if errors.Is(err, io.EOF) {
				return nil
			}
			if err != nil {
				return fmt.Errorf("multipart: %w", err)
			}
			if *count >= maxParts {
				return errors.New("too many parts – the rest is not shown")
			}
			if err := walk(part, part.Header, depth+1, count, visit); err != nil {
				return err
			}
		}
	}
	*count++
	return visit(*count, h, r)
}

func describe(idx int, h textproto.Header) Part {
	mh := message.Header{Header: h}
	mt, params, err := mh.ContentType()
	if err != nil || mt == "" {
		mt = "text/plain"
	}
	pt := Part{Index: idx, ContentType: strings.ToLower(mt)}
	ah := mail.AttachmentHeader{Header: mh}
	if fn, err := ah.Filename(); err == nil && fn != "" {
		pt.Filename = fn
	} else if n := params["name"]; n != "" {
		if dec, derr := (&mime.WordDecoder{}).DecodeHeader(n); derr == nil {
			n = dec
		}
		pt.Filename = n
	}
	pt.ContentID = strings.Trim(strings.TrimSpace(h.Get("Content-Id")), "<>")
	disp, _, _ := mh.ContentDisposition()
	switch {
	case strings.EqualFold(disp, "attachment"):
		pt.Attachment = true
	case pt.ContentType == "message/rfc822":
		pt.Attachment = true
		if pt.Filename == "" {
			pt.Filename = "message.eml"
		}
	case pt.Filename != "" && !strings.HasPrefix(pt.ContentType, "text/"):
		pt.Attachment = true
	}
	return pt
}

// transferDecoded removes the transfer encoding (base64, quoted-printable)
// but never converts the charset: attachment bytes stay exactly as sent.
func transferDecoded(h textproto.Header, body io.Reader) io.Reader {
	h2 := textproto.Header{}
	if cte := h.Get("Content-Transfer-Encoding"); cte != "" {
		h2.Set("Content-Transfer-Encoding", cte)
	}
	h2.Set("Content-Type", "application/octet-stream")
	e, err := message.New(message.Header{Header: h2}, body)
	if err != nil && e == nil {
		return body
	}
	return e.Body
}

// readText decodes a text part to UTF-8 (unknown charsets are read as-is).
func readText(h textproto.Header, body io.Reader, limit int64) (string, int64, error) {
	r := transferDecoded(h, body)
	_, params, _ := (&message.Header{Header: h}).ContentType()
	cs := strings.ToLower(params["charset"])
	if cs != "" && cs != "utf-8" && cs != "us-ascii" && message.CharsetReader != nil {
		if cr, err := message.CharsetReader(cs, r); err == nil {
			r = cr
		}
	}
	var buf bytes.Buffer
	n, err := io.Copy(&buf, io.LimitReader(r, limit))
	// Discard (but count) the rest.
	rest, _ := io.Copy(io.Discard, r)
	s := buf.String()
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "�")
	}
	return s, n + rest, err
}

// ExtractPart returns the transfer-decoded bytes of leaf idx (no charset
// conversion – the exact attachment).
func ExtractPart(raw []byte, idx int) (Part, []byte, error) {
	br := bufio.NewReader(bytes.NewReader(raw))
	th, _ := textproto.ReadHeader(br)
	var (
		found Part
		data  []byte
		ok    bool
	)
	count := 0
	errStop := errors.New("stop")
	err := walk(br, th, 0, &count, func(i int, h textproto.Header, body io.Reader) error {
		if i != idx {
			return nil
		}
		found = describe(i, h)
		b, err := io.ReadAll(transferDecoded(h, body))
		if err != nil {
			return err
		}
		data, ok, found.Size = b, true, int64(len(b))
		return errStop
	})
	if !ok {
		if err != nil && !errors.Is(err, errStop) {
			return Part{}, nil, err
		}
		return Part{}, nil, fmt.Errorf("part %d not found", idx)
	}
	return found, data, nil
}

func firstChars(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := n
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}
