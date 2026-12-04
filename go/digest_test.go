package core

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"strings"
	"testing"
)

// The digest the binary carries is the digest of the files on disk, made the documented way.
func TestDigestIsOfTheFilesOnDisk(t *testing.T) {
	files := Files()
	if len(files) < 5 {
		t.Fatalf("only %v", files)
	}
	var lines strings.Builder
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			t.Errorf("a test is part of the digest: %s", path)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(data)
		lines.WriteString(path + "\x00" + hex.EncodeToString(sum[:]) + "\n")
	}
	total := sha256.Sum256([]byte(lines.String()))
	if want := hex.EncodeToString(total[:]); Digest() != want {
		t.Errorf("digest %s, files on disk give %s", Digest(), want)
	}
}
