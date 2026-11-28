// Package secrets stores account passwords in the OS keychain (Windows
// Credential Manager, macOS Keychain, Linux Secret Service). If no keychain
// is available, passwords are kept in memory for the current session only and
// are never written to disk.
package secrets

import (
	"errors"
	"log/slog"
	"sync"

	"github.com/zalando/go-keyring"
)

// ErrNotFound is returned when no password is stored for an account.
var ErrNotFound = errors.New("password not found")

type Store struct {
	service string // keychain service name, e.g. "MailArchive"
	mu      sync.RWMutex
	memory  map[string]string // fallback when the keychain is unavailable
}

// New creates a store using the given keychain service name. Dev mode uses a
// separate name so it never touches the passwords of a real installation.
func New(service string) *Store {
	return &Store{service: service, memory: map[string]string{}}
}

// Set stores the password. persisted is false if the keychain was unavailable
// and the password only lives in memory until the app quits.
func (s *Store) Set(accountID, password string) (persisted bool, err error) {
	if err := keyring.Set(s.service, accountID, password); err != nil {
		slog.Warn("keychain unavailable, keeping password in memory", "account", accountID, "err", err)
		s.mu.Lock()
		s.memory[accountID] = password
		s.mu.Unlock()
		return false, nil
	}
	s.mu.Lock()
	delete(s.memory, accountID)
	s.mu.Unlock()
	return true, nil
}

// Get returns the stored password.
func (s *Store) Get(accountID string) (string, error) {
	s.mu.RLock()
	pw, ok := s.memory[accountID]
	s.mu.RUnlock()
	if ok {
		return pw, nil
	}
	pw, err := keyring.Get(s.service, accountID)
	if errors.Is(err, keyring.ErrNotFound) {
		return "", ErrNotFound
	}
	if err != nil {
		slog.Warn("keychain read failed", "account", accountID, "err", err)
		return "", ErrNotFound
	}
	return pw, nil
}

// Has reports whether a password is available for the account.
func (s *Store) Has(accountID string) bool {
	_, err := s.Get(accountID)
	return err == nil
}

// Delete removes the password from the keychain and memory.
func (s *Store) Delete(accountID string) {
	s.mu.Lock()
	delete(s.memory, accountID)
	s.mu.Unlock()
	if err := keyring.Delete(s.service, accountID); err != nil && !errors.Is(err, keyring.ErrNotFound) {
		slog.Warn("keychain delete failed", "account", accountID, "err", err)
	}
}
