package seal

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// The sizes that matter to a format in pieces: nothing, less than a piece, exactly one, and several with a
// short last one.
var sealedSizes = []int{0, 5, filePiece, 2*filePiece + 4321}

func TestSealBytesFormat(t *testing.T) {
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	for _, size := range sealedSizes {
		file := make([]byte, size)
		_, _ = rand.Read(file)
		sealed, err := SealBytes(key, "att:c:e:original", file)
		if err != nil {
			t.Fatal(err)
		}
		pieces := max(1, (size+filePiece-1)/filePiece)
		if len(sealed) != 12+size+16*pieces || string(sealed[:4]) != "CCF1" {
			t.Errorf("%d bytes sealed to %d, starting %q", size, len(sealed), sealed[:4])
		}
		if size > 0 && bytes.Contains(sealed, file[:min(size, 32)]) {
			t.Errorf("%d bytes: the sealed file holds the file as it was", size)
		}
		opened, err := OpenBytes(key, "att:c:e:original", sealed)
		if err != nil || !bytes.Equal(opened, file) {
			t.Errorf("%d bytes do not open again: %v", size, err)
		}
		// Bound to its row, and whole: another aad, a changed byte or a missing end do not open.
		if _, err = OpenBytes(key, "att:c:e:preview", sealed); err == nil {
			t.Errorf("%d bytes opened under another aad", size)
		}
		changed := append([]byte(nil), sealed...)
		changed[len(changed)-1] ^= 1
		if _, err = OpenBytes(key, "att:c:e:original", changed); err == nil {
			t.Errorf("%d bytes opened with a changed byte", size)
		}
		if size > filePiece {
			if _, err = OpenBytes(key, "att:c:e:original", sealed[:12+filePiece+16]); err == nil {
				t.Errorf("%d bytes opened without their last pieces", size)
			}
		}
		again, _ := SealBytes(key, "att:c:e:original", file)
		if bytes.Equal(again, sealed) {
			t.Errorf("%d bytes sealed twice the same way", size)
		}
	}
}

// What Go seals, crypto.ts opens the way the Worker does: the file's key with the user's data key, then
// the file with openBytes. Needs node; skipped without it.
func TestSealFileAgainstCore(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not found")
	}
	script, _ := filepath.Abs("testdata/sealfile.mjs")
	if _, err := os.Stat(script); err != nil {
		t.Skip("testdata/sealfile.mjs not found")
	}
	run := func(in, out any) {
		t.Helper()
		body, _ := json.Marshal(in)
		cmd := exec.Command(node, "--experimental-strip-types", "--no-warnings", script, string(body))
		cmd.Stderr = os.Stderr
		answer, err := cmd.Output()
		if err != nil {
			t.Fatalf("node: %v", err)
		}
		if err := json.Unmarshal(answer, out); err != nil {
			t.Fatalf("node said %q", answer)
		}
	}
	var keys struct{ PublicKey, DataKey string }
	run(map[string]string{"op": "keys"}, &keys)
	ephPublic, key, err := NewEpoch(keys.PublicKey)
	if err != nil {
		t.Fatal(err)
	}

	type sealedFile struct {
		Path    string `json:"path"`
		KeyCt   string `json:"keyCt"`
		AAD     string `json:"aad"`
		OpenAAD string `json:"openAad,omitempty"`
	}
	dir := t.TempDir()
	var files []sealedFile
	var sums []string
	for i, size := range sealedSizes {
		file := make([]byte, size)
		_, _ = rand.Read(file)
		variant := []string{"original", "preview"}[i%2]
		sealed, keyCt, err := SealFile(key, "chat-1", "$evt:cc", variant, file)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, "sealed"+string(rune('a'+i)))
		if err = os.WriteFile(path, sealed, 0o600); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(file)
		files = append(files, sealedFile{Path: path, KeyCt: keyCt, AAD: AttachmentAAD("chat-1", "$evt:cc", variant)})
		sums = append(sums, hex.EncodeToString(sum[:]))
	}
	// The same sealed file asked for as another message's: core must refuse it.
	wrong := files[1]
	wrong.OpenAAD = AttachmentAAD("chat-1", "$other:cc", "preview")
	files = append(files, wrong)

	var opened []struct {
		Size   int    `json:"size"`
		SHA256 string `json:"sha256"`
		Error  string `json:"error"`
	}
	run(map[string]any{"op": "open", "dataKey": keys.DataKey, "publicKey": keys.PublicKey, "ephPublic": ephPublic, "files": files}, &opened)
	if len(opened) != len(files) {
		t.Fatalf("core answered for %d of %d files", len(opened), len(files))
	}
	for i, size := range sealedSizes {
		if opened[i].Error != "" || opened[i].Size != size || opened[i].SHA256 != sums[i] {
			t.Errorf("core opened %d bytes as %+v", size, opened[i])
		}
	}
	if opened[len(sealedSizes)].Error == "" {
		t.Error("core opened a file under another message's aad")
	}
}
