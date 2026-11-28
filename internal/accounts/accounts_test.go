package accounts

import (
	"os"
	"path/filepath"
	"testing"
)

// An id collision must never reuse or delete another
// account's folder.
func TestCreateNeverReusesExistingFolder(t *testing.T) {
	root := t.TempDir()
	s := NewStore(root)
	first, err := s.Create(Account{Label: "Alt", Email: "max@gmx.de"})
	if err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(s.Dir(first.ID), "packs", "000001.pack")
	os.WriteFile(marker, []byte("wertvolle Daten"), 0o600)

	calls := 0
	idGen = func(email string) string {
		calls++
		if calls == 1 {
			return first.ID // forced collision
		}
		return newID(email)
	}
	defer func() { idGen = newID }()

	second, err := s.Create(Account{Label: "Neu", Email: "max@gmx.de"})
	if err != nil {
		t.Fatal(err)
	}
	if second.ID == first.ID {
		t.Fatal("collision reused the existing account id")
	}
	if got, _ := s.Get(first.ID); got.Label != "Alt" {
		t.Fatalf("existing account was overwritten: %+v", got)
	}
	if b, err := os.ReadFile(marker); err != nil || string(b) != "wertvolle Daten" {
		t.Fatal("existing archive data was touched")
	}
}

func TestUnreadableAccountIsListed(t *testing.T) {
	root := t.TempDir()
	s := NewStore(root)
	a, _ := s.Create(Account{Label: "A", Email: "a@b.de"})
	os.WriteFile(filepath.Join(s.Dir(a.ID), "account.json"), []byte("{kaputt"), 0o600)
	list, err := s.List()
	if err != nil || len(list) != 1 || list[0].Broken == "" {
		t.Fatalf("broken account must stay visible: %+v %v", list, err)
	}
}

func TestRenamedAccountFolderIsListed(t *testing.T) {
	root := t.TempDir()
	s := NewStore(root)
	a, _ := s.Create(Account{Label: "A", Email: "a@b.de"})
	os.Rename(s.Dir(a.ID), filepath.Join(root, "accounts", a.ID+" - Kopie"))
	os.MkdirAll(filepath.Join(root, "accounts", "leerer-ordner"), 0o700) // no archive: ignored
	list, _ := s.List()
	if len(list) != 1 || list[0].Broken == "" {
		t.Fatalf("renamed archive folder must be visible: %+v", list)
	}
}
