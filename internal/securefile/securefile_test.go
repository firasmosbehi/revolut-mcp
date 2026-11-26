package securefile

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRead(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "d")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "f")
	if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if b, err := Read(p); err != nil || string(b) != "x" {
		t.Fatal(string(b), err)
	}
	sub := filepath.Join(dir, "sub")
	os.Mkdir(sub, 0o700)
	if _, err := Read(sub); err == nil {
		t.Error("directory accepted")
	}
	getuid = func() int { return os.Getuid() + 1 }
	defer func() { getuid = os.Getuid }()
	if _, err := Read(p); err == nil {
		t.Error("file owned by another user accepted")
	}
}
