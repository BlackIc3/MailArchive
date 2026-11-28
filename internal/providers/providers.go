// Package providers contains IMAP server presets for common (mostly German)
// mail providers and a best-effort autodetection for unknown domains.
package providers

import (
	"context"
	"net"
	"sort"
	"strings"
	"time"
)

// Security is the transport security of an IMAP connection. Plain-text
// connections are intentionally not supported.
type Security string

const (
	SecurityTLS      Security = "tls"      // implicit TLS, usually port 993
	SecurityStartTLS Security = "starttls" // STARTTLS upgrade, usually port 143
)

// Preset describes a known provider.
type Preset struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Domains  []string `json:"domains"`
	Host     string   `json:"host"`
	Port     int      `json:"port"`
	Security Security `json:"security"`
	// HintKey refers to a UI translation key with provider-specific advice
	// (e.g. "IMAP must be enabled in the web settings"). Empty if none.
	HintKey string `json:"hintKey,omitempty"`
	// StartConns / MaxConns bound the adaptive connection pool. These are
	// conservative defaults; the archive job adapts within these limits.
	StartConns int `json:"startConns"`
	MaxConns   int `json:"maxConns"`
}

const (
	defaultStartConns = 2
	defaultMaxConns   = 4
)

var presets = []Preset{
	{ID: "gmx", Name: "GMX", Domains: []string{"gmx.de", "gmx.net", "gmx.at", "gmx.ch", "gmx.com", "gmx.eu"},
		Host: "imap.gmx.net", Port: 993, Security: SecurityTLS, HintKey: "provider.hint.enableImapWeb"},
	{ID: "webde", Name: "WEB.DE", Domains: []string{"web.de"},
		Host: "imap.web.de", Port: 993, Security: SecurityTLS, HintKey: "provider.hint.enableImapWeb"},
	{ID: "1und1", Name: "1&1", Domains: []string{"online.de", "onlinehome.de", "1und1.de"},
		Host: "imap.1und1.de", Port: 993, Security: SecurityTLS},
	{ID: "ionos", Name: "IONOS", Domains: []string{"ionos.de", "ionos.com"},
		Host: "imap.ionos.de", Port: 993, Security: SecurityTLS},
	{ID: "tonline", Name: "T-Online", Domains: []string{"t-online.de", "magenta.de"},
		Host: "secureimap.t-online.de", Port: 993, Security: SecurityTLS, HintKey: "provider.hint.tonlinePassword"},
	{ID: "strato", Name: "Strato", Domains: []string{"strato.de"},
		Host: "imap.strato.de", Port: 993, Security: SecurityTLS},
	{ID: "freenet", Name: "freenet", Domains: []string{"freenet.de"},
		Host: "mx.freenet.de", Port: 993, Security: SecurityTLS, HintKey: "provider.hint.enableImapWeb"},
	{ID: "posteo", Name: "Posteo", Domains: []string{"posteo.de", "posteo.net", "posteo.org", "posteo.eu"},
		Host: "posteo.de", Port: 993, Security: SecurityTLS},
	{ID: "mailboxorg", Name: "mailbox.org", Domains: []string{"mailbox.org"},
		Host: "imap.mailbox.org", Port: 993, Security: SecurityTLS},
}

func init() {
	for i := range presets {
		if presets[i].StartConns == 0 {
			presets[i].StartConns = defaultStartConns
		}
		if presets[i].MaxConns == 0 {
			presets[i].MaxConns = defaultMaxConns
		}
	}
	sort.SliceStable(presets, func(i, j int) bool {
		return strings.ToLower(presets[i].Name) < strings.ToLower(presets[j].Name)
	})
}

// RegisterDev adds the local test server preset (development mode only).
// Addresses ending in @dev.local are matched to it.
func RegisterDev(host string, port int) {
	presets = append([]Preset{{
		ID: "dev", Name: "Dev-Testserver", Domains: []string{"dev.local"},
		Host: host, Port: port, Security: SecurityTLS, HintKey: "provider.hint.dev",
		StartConns: defaultStartConns, MaxConns: defaultMaxConns,
	}}, presets...)
}

// All returns all presets, sorted by name.
func All() []Preset {
	out := make([]Preset, len(presets))
	copy(out, presets)
	return out
}

// ByID returns the preset with the given id.
func ByID(id string) (Preset, bool) {
	for _, p := range presets {
		if p.ID == id {
			return p, true
		}
	}
	return Preset{}, false
}

// ByEmail returns the preset whose domain list contains the e-mail's domain.
func ByEmail(email string) (Preset, bool) {
	d := Domain(email)
	if d == "" {
		return Preset{}, false
	}
	for _, p := range presets {
		for _, pd := range p.Domains {
			if pd == d {
				return p, true
			}
		}
	}
	return Preset{}, false
}

// Domain extracts the lower-cased domain part of an e-mail address.
func Domain(email string) string {
	email = strings.TrimSpace(email)
	at := strings.LastIndexByte(email, '@')
	if at < 0 || at == len(email)-1 {
		return ""
	}
	return strings.ToLower(email[at+1:])
}

// Suggestion is the result of Detect.
type Suggestion struct {
	PresetID string   `json:"presetId,omitempty"` // empty if no preset matched
	Host     string   `json:"host"`
	Port     int      `json:"port"`
	Security Security `json:"security"`
	HintKey  string   `json:"hintKey,omitempty"`
	Source   string   `json:"source"` // "preset", "srv", "guess"
}

// Detect suggests server settings for an e-mail address: first a preset
// match, then a DNS SRV lookup (RFC 6186), finally the "imap.<domain>" guess.
// Only the domain is ever sent over the network (to the DNS resolver).
func Detect(ctx context.Context, email string) (Suggestion, bool) {
	if p, ok := ByEmail(email); ok {
		return Suggestion{PresetID: p.ID, Host: p.Host, Port: p.Port, Security: p.Security, HintKey: p.HintKey, Source: "preset"}, true
	}
	domain := Domain(email)
	if domain == "" {
		return Suggestion{}, false
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	var r net.Resolver
	for _, srv := range []struct {
		service string
		sec     Security
	}{{"imaps", SecurityTLS}, {"imap", SecurityStartTLS}} {
		_, addrs, err := r.LookupSRV(ctx, srv.service, "tcp", domain)
		if err != nil || len(addrs) == 0 {
			continue
		}
		target := strings.TrimSuffix(addrs[0].Target, ".")
		if target == "" { // "." target means "service not available"
			continue
		}
		return Suggestion{Host: target, Port: int(addrs[0].Port), Security: srv.sec, Source: "srv"}, true
	}
	return Suggestion{Host: "imap." + domain, Port: 993, Security: SecurityTLS, Source: "guess"}, true
}
