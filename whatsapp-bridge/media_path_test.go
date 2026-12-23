package main

import (
	"crypto/sha256"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSafeFilename(t *testing.T) {
	for in, want := range map[string]string{
		"Rechnung 12.pdf": "Rechnung 12.pdf",
		"../../.zshrc":    "zshrc",
		"/etc/passwd":     "passwd",
		`..\..\evil.exe`:  "evil.exe",
		"..":              "media",
		"":                "media",
		"a/":              "media",
		"x\x00y\n.pdf":    "x_y_.pdf",
		"Übung.docx":      "Übung.docx",
	} {
		if got := safeFilename(in); got != want {
			t.Errorf("safeFilename(%q) = %q, want %q", in, got, want)
		}
	}
	long := safeFilename(strings.Repeat("ü", 300) + ".pdf")
	if len(long) > maxFilenameBytes || !strings.HasSuffix(long, ".pdf") {
		t.Errorf("long name not shortened: %d bytes", len(long))
	}
}

func TestMediaPathStaysInsideAndSeparatesSameName(t *testing.T) {
	dir := t.TempDir()
	a, b := sha256.Sum256([]byte("a")), sha256.Sum256([]byte("b"))
	name := "image_20261224_100000.jpg"
	if err := os.WriteFile(filepath.Join(dir, name), []byte("a"), 0o600); err != nil {
		t.Fatal(err)
	}
	if p, ok := mediaPath(dir, name, a[:]); !ok || filepath.Base(p) != name {
		t.Errorf("existing file not reused: %s %v", p, ok)
	}
	p, ok := mediaPath(dir, name, b[:])
	if ok || filepath.Base(p) == name {
		t.Errorf("wrong file returned for different content: %s %v", p, ok)
	}
	if err := os.WriteFile(p, []byte("b"), 0o600); err != nil {
		t.Fatal(err)
	}
	if again, ok := mediaPath(dir, name, b[:]); !ok || again != p {
		t.Errorf("downloaded file not found again")
	}
	if p, _ := mediaPath(dir, "../../x.pdf", a[:]); filepath.Dir(p) != dir {
		t.Errorf("path leaves media directory: %s", p)
	}
}

func TestDirectPathKeepsSignature(t *testing.T) {
	got := extractDirectPathFromURL("https://mmg.whatsapp.net/v/t62/a.enc?ccb=1&oh=x&oe=y")
	if got != "/v/t62/a.enc?ccb=1&oh=x&oe=y" {
		t.Error(got)
	}
	if got := extractDirectPathFromURL("https://mmg.whatsapp.net/d/f/a.enc"); got != "/d/f/a.enc?" {
		t.Error(got)
	}
}
