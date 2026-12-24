package main

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode"
)

const maxFilenameBytes = 200

// safeFilename reduces a filename to a single harmless path component.
// Document names are chosen by the sender, so "../../x" must not leave the
// media directory and a leading dot must not create hidden files.
func safeFilename(name string) string {
	name = strings.ReplaceAll(name, "\\", "/")
	name = name[strings.LastIndex(name, "/")+1:]
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == ':' {
			return '_'
		}
		return r
	}, name)
	name = strings.TrimLeft(strings.TrimSpace(name), ".")
	if name == "" {
		return "media"
	}
	ext := filepath.Ext(name)
	if len(ext) > 20 {
		ext = ""
	}
	if stem := strings.TrimSuffix(name, ext); len(stem)+len(ext) > maxFilenameBytes {
		name = strings.ToValidUTF8(stem[:maxFilenameBytes-len(ext)], "") + ext
	}
	return name
}

// mediaPath returns where a media file belongs and whether it is already there.
// Generated names only have a resolution of one second, so several images
// share a name. The content hash keeps them apart. Files stored under the
// plain name by older versions are reused if their content matches.
func mediaPath(chatDir, filename string, fileSHA256 []byte) (path string, exists bool) {
	name := safeFilename(filename)
	plain := filepath.Join(chatDir, name)
	if len(fileSHA256) == 0 {
		_, err := os.Stat(plain)
		return plain, err == nil
	}
	if hasSHA256(plain, fileSHA256) {
		return plain, true
	}
	ext := filepath.Ext(name)
	hashed := filepath.Join(chatDir,
		strings.TrimSuffix(name, ext)+"_"+hex.EncodeToString(fileSHA256)[:12]+ext)
	return hashed, hasSHA256(hashed, fileSHA256)
}

func hasSHA256(path string, want []byte) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return false
	}
	return string(h.Sum(nil)) == string(want)
}

// mediaURL returns where to download from. Channel media only have a direct path.
func mediaURL(m interface {
	GetURL() string
	GetDirectPath() string
}) string {
	// Some channel media carry a bare host name or a label instead of a URL.
	url := m.GetURL()
	if _, path, _ := strings.Cut(url, ".net/"); path == "" && m.GetDirectPath() != "" {
		return m.GetDirectPath()
	}
	return url
}

// extractDirectPathFromURL returns path and query of a WhatsApp media URL.
// The query carries the signature (oh, oe); without it the server answers 403.
func extractDirectPathFromURL(url string) string {
	rest, isPath := strings.CutPrefix(url, "/")
	if !isPath {
		var found bool
		if _, rest, found = strings.Cut(url, ".net/"); !found {
			return url
		}
	}
	if !strings.Contains(rest, "?") {
		// whatsmeow appends "&hash=...", which needs an existing query.
		rest += "?"
	}
	return "/" + rest
}
