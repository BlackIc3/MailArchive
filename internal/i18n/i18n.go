// Package i18n detects the OS language and provides the few strings the Go
// side shows directly (tray menu). All other UI text lives in the web UI.
package i18n

import (
	"fmt"
	"strings"
)

// Resolve turns a language setting ("auto", "de", "en") into "de" or "en".
func Resolve(setting string) string {
	switch setting {
	case "de", "en":
		return setting
	}
	return FromLocale(SystemLocale())
}

// FromLocale maps a locale like "de_DE.UTF-8", "de-AT" or "en-US" to a
// supported language. German locales map to "de", everything else to "en".
func FromLocale(locale string) string {
	l := strings.ToLower(strings.TrimSpace(locale))
	if strings.HasPrefix(l, "de") {
		return "de"
	}
	return "en"
}

var catalog = map[string]map[string]string{
	"de": {
		"tray.open":       "MailArchive öffnen",
		"tray.openFolder": "Archivordner öffnen",
		"tray.quit":       "Beenden",
		"tray.idle":       "Bereit",
		"tray.running":    "%d Vorgang läuft",
		"tray.runningN":   "%d Vorgänge laufen",
		"tray.progress":   "%s: %d %%",
	},
	"en": {
		"tray.open":       "Open MailArchive",
		"tray.openFolder": "Open archive folder",
		"tray.quit":       "Quit",
		"tray.idle":       "Ready",
		"tray.running":    "%d task running",
		"tray.runningN":   "%d tasks running",
		"tray.progress":   "%s: %d %%",
	},
}

// T returns the translation of key in lang, formatted with args.
func T(lang, key string, args ...any) string {
	s, ok := catalog[lang][key]
	if !ok {
		s, ok = catalog["en"][key]
		if !ok {
			return key
		}
	}
	if len(args) > 0 {
		return fmt.Sprintf(s, args...)
	}
	return s
}
