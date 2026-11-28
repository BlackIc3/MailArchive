// Package config manages app-level settings (settings.json in the OS config
// directory) and well-known paths.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

const AppName = "MailArchive"

// Settings are the persisted app settings.
type Settings struct {
	ArchiveRoot string `json:"archiveRoot"`
	Language    string `json:"language"` // "auto", "de", "en"
	Theme       string `json:"theme"`    // "auto" (follow the OS), "light", "dark"
}

// Store loads and saves settings. It is safe for concurrent use.
type Store struct {
	mu       sync.RWMutex
	path     string
	settings Settings
}

// Dir returns the app's config directory, e.g.
// %AppData%\MailArchive, ~/Library/Application Support/MailArchive,
// ~/.config/MailArchive. A non-empty override is used instead (dev mode).
// The directory is created if missing.
func Dir(override string) (string, error) {
	dir := override
	if dir == "" {
		base, err := os.UserConfigDir()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(base, AppName)
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	return dir, nil
}

// DefaultArchiveRoot returns ~/Documents/MailArchive (or ~/MailArchive if
// there is no Documents folder).
func DefaultArchiveRoot() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return AppName
	}
	docs := filepath.Join(home, "Documents")
	if st, err := os.Stat(docs); err == nil && st.IsDir() {
		return filepath.Join(docs, AppName)
	}
	return filepath.Join(home, AppName)
}

// DefaultExportDir suggests ~/Documents/MailArchive-Export.
func DefaultExportDir() string {
	return filepath.Join(filepath.Dir(DefaultArchiveRoot()), AppName+"-Export")
}

// Open loads settings from dir/settings.json, creating defaults if needed.
// defaultRoot is the archive root for a fresh install ("" = DefaultArchiveRoot).
func Open(dir, defaultRoot string) (*Store, error) {
	s := &Store{path: filepath.Join(dir, "settings.json")}
	data, err := os.ReadFile(s.path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		s.settings = Settings{}
	case err != nil:
		return nil, err
	default:
		if err := json.Unmarshal(data, &s.settings); err != nil {
			return nil, fmt.Errorf("settings.json is corrupt: %w", err)
		}
	}
	changed := false
	if s.settings.ArchiveRoot == "" {
		s.settings.ArchiveRoot = defaultRoot
		if s.settings.ArchiveRoot == "" {
			s.settings.ArchiveRoot = DefaultArchiveRoot()
		}
		changed = true
	}
	if !ValidLanguage(s.settings.Language) {
		s.settings.Language = "auto"
		changed = true
	}
	if !ValidTheme(s.settings.Theme) {
		s.settings.Theme = "auto"
		changed = true
	}
	if changed {
		if err := s.saveLocked(); err != nil {
			return nil, err
		}
	}
	return s, nil
}

// ValidLanguage reports whether lang is a supported setting value.
func ValidLanguage(lang string) bool {
	return lang == "auto" || lang == "de" || lang == "en"
}

// ValidTheme reports whether theme is a supported setting value.
func ValidTheme(theme string) bool {
	return theme == "auto" || theme == "light" || theme == "dark"
}

// Get returns a copy of the current settings.
func (s *Store) Get() Settings {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.settings
}

// Update applies fn to the settings and persists the result.
func (s *Store) Update(fn func(*Settings) error) (Settings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.settings
	if err := fn(&next); err != nil {
		return s.settings, err
	}
	prev := s.settings
	s.settings = next
	if err := s.saveLocked(); err != nil {
		s.settings = prev
		return prev, err
	}
	return next, nil
}

func (s *Store) saveLocked() error {
	data, err := json.MarshalIndent(s.settings, "", "  ")
	if err != nil {
		return err
	}
	return WriteFileAtomic(s.path, data, 0o600)
}

// WriteFileAtomic writes data to a temp file and renames it into place.
func WriteFileAtomic(path string, data []byte, perm os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName) // no-op after a successful rename
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpName, perm); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}
