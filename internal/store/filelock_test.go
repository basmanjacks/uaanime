//go:build unix

package store

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// Спільний лок тримає скільки завгодно глядачів, а зайняти файл можна лише
// тоді, коли не дивиться ніхто.
func TestShareAndClaimFile(t *testing.T) {
	busy := errors.New("зайнято")
	path := filepath.Join(t.TempDir(), "a.ts")
	if _, err := ClaimFile(path, busy); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("ClaimFile без файла = %v", err)
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("лок створив файл")
	}
	if err := os.WriteFile(path, []byte("x"), 0o444); err != nil {
		t.Fatal(err)
	}
	first, err := ShareFile(path)
	if err != nil {
		t.Fatal(err)
	}
	second, err := ShareFile(path)
	if err != nil {
		t.Fatalf("другий глядач: %v", err)
	}
	_ = first.Close()
	if _, err := ClaimFile(path, busy); !errors.Is(err, busy) {
		t.Fatalf("ClaimFile під час перегляду = %v", err)
	}
	_ = second.Close()
	claim, err := ClaimFile(path, busy)
	if err != nil {
		t.Fatalf("ClaimFile після перегляду: %v", err)
	}
	if _, err := ShareFile(path); err == nil {
		t.Fatal("ShareFile пройшов крізь виключний лок")
	}
	_ = claim.Close()
}
