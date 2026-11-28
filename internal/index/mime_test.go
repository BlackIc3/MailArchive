package index

import (
	"strings"
	"testing"
)

const multipartMail = "From: =?iso-8859-1?q?J=FCrgen_M=FCller?= <Juergen@Example.DE>\r\n" +
	"To: Anna <anna@example.org>, bob@example.org\r\n" +
	"Subject: =?utf-8?b?U3Ryb21yZWNobnVuZyBNw6Ryeg==?=\r\n" +
	"Date: Tue, 14 Mar 2017 10:30:00 +0100\r\n" +
	"Message-ID: <abc@example.de>\r\n" +
	"Content-Type: multipart/mixed; boundary=outer\r\n\r\n" +
	"--outer\r\nContent-Type: multipart/alternative; boundary=alt\r\n\r\n" +
	"--alt\r\nContent-Type: text/plain; charset=iso-8859-1\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\nHallo J=FCrgen, anbei die Rechnung.\r\n" +
	"--alt\r\nContent-Type: multipart/related; boundary=rel\r\n\r\n" +
	"--rel\r\nContent-Type: text/html; charset=utf-8\r\n\r\n<p onclick=\"x()\">Hallo <b>Jürgen</b><img src=\"cid:logo1\"><img src=\"https://tracker.example/p.gif\"><script>alert(1)</script></p>\r\n" +
	"--rel\r\nContent-Type: image/png\r\nContent-ID: <logo1>\r\nContent-Transfer-Encoding: base64\r\n\r\niVBORw0KGgo=\r\n" +
	"--rel--\r\n--alt--\r\n" +
	"--outer\r\nContent-Type: text/csv; charset=iso-8859-1; name=\"Liste.csv\"\r\nContent-Disposition: attachment; filename=\"Liste.csv\"\r\nContent-Transfer-Encoding: base64\r\n\r\nR3L832U7MTIK\r\n" +
	"--outer--\r\n"

func TestParseStructure(t *testing.T) {
	p, err := Parse([]byte(multipartMail))
	if err != nil {
		t.Fatal(err)
	}
	if p.Subject != "Stromrechnung März" || p.From[0].Name != "Jürgen Müller" || p.From[0].Addr != "juergen@example.de" {
		t.Fatalf("headers: %+v", p)
	}
	if len(p.To) != 2 || p.MessageID != "abc@example.de" || p.Date.Year() != 2017 {
		t.Fatalf("headers: %+v", p)
	}
	if !strings.Contains(p.Text, "Hallo Jürgen, anbei die Rechnung") || p.TextOnly {
		t.Fatalf("body: %q textOnly=%v", p.Text, p.TextOnly)
	}
	atts := p.Attachments()
	if len(atts) != 1 || atts[0].Filename != "Liste.csv" {
		t.Fatalf("attachments: %+v (all parts %+v)", atts, p.Parts)
	}
	var inline bool
	for _, pt := range p.Parts {
		inline = inline || (pt.Inline && pt.ContentID == "logo1")
	}
	if !inline {
		t.Fatal("cid image must be inline, not an attachment")
	}
}

// Attachments are delivered byte-exact (no charset conversion).
func TestExtractPartIsExact(t *testing.T) {
	p, _ := Parse([]byte(multipartMail))
	att := p.Attachments()[0]
	pt, data, err := ExtractPart([]byte(multipartMail), att.Index)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "Grüße;12\n"[:0]+"Gr\xfc\xdfe;12\n" || pt.Filename != "Liste.csv" {
		t.Fatalf("attachment bytes changed: %q", data)
	}
}

func TestPrepareHTML(t *testing.T) {
	p, _ := Parse([]byte(multipartMail))
	out, blocked := PrepareHTML(p.HTML, func(cid string) string { return "/part/" + cid }, false)
	for _, bad := range []string{"<script", "onclick", "https://tracker.example"} {
		if strings.Contains(out, bad+"\"") || strings.Contains(out, bad) && bad != "https://tracker.example" {
			t.Fatalf("unsafe content kept (%s): %s", bad, out)
		}
	}
	if blocked != 1 || !strings.Contains(out, `src="/part/logo1"`) || !strings.Contains(out, `data-blocked-src="https://tracker.example/p.gif"`) {
		t.Fatalf("blocked=%d out=%s", blocked, out)
	}
	out, blocked = PrepareHTML(p.HTML, func(string) string { return "" }, true)
	if blocked != 0 || !strings.Contains(out, `src="https://tracker.example/p.gif"`) {
		t.Fatalf("remote images must load when allowed: %s", out)
	}
	for _, evil := range []string{
		`<a href="javascript:alert(1)">x</a>`, `<a href=" JaVaScRiPt:alert(1)">x</a>`,
		`<meta http-equiv="refresh" content="0;url=https://evil">`, `<iframe src="https://evil"></iframe>`,
		`<form action="https://evil"><input name=a></form>`, `<base href="https://evil/">`,
		`<img src=x onerror=alert(1)>`, `<object data="x.swf"></object>`,
	} {
		out, _ := PrepareHTML(evil, func(string) string { return "" }, false)
		l := strings.ToLower(out)
		for _, bad := range []string{"javascript:", "<meta", "<iframe", "<form", "<input", "<base", "onerror", "<object", "https://evil"} {
			if strings.Contains(l, bad) {
				t.Errorf("%q → %q still contains %q", evil, out, bad)
			}
		}
	}
}

func TestParseNeverFailsOnGarbage(t *testing.T) {
	for _, raw := range []string{
		"", "no header at all", "Content-Type: multipart/mixed; boundary=x\r\n\r\n--x\r\nbroken",
		"Subject: =?unknown-charset?q?abc?=\r\nContent-Type: text/plain; charset=klingon\r\n\r\nqapla",
		strings.Repeat("Content-Type: multipart/mixed; boundary=a\r\n\r\n--a\r\n", 50),
	} {
		if _, err := Parse([]byte(raw)); err != nil {
			t.Errorf("%q: %v", raw[:min(len(raw), 30)], err)
		}
	}
}
