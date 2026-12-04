package seal

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"errors"
)

// Sealing a message's file. It is the Go half of sealBytes in crypto.ts and sealFile in gateway/seal.ts: what is sealed here the Worker opens (openBytes, openBytesStream), so every byte of
// the format must match.
//
// A sealed file is "CCF1" || prefix (8 random bytes) || pieces. Each piece is up to filePiece bytes of the
// file sealed with AES-256-GCM: its nonce is the prefix and the piece's index, and its additional data names
// the row, the index and whether it is the last piece, so pieces cannot be reordered, dropped or cut off
// unnoticed. In pieces, so that a large file is opened as a stream without holding it in memory.

const (
	filePiece    = 1024 * 1024
	filePrefix   = 8
	fileTagBytes = 16
)

var fileMagic = []byte("CCF1")

// SealBytes seals a whole file held in memory with a raw AES-256 key.
func SealBytes(key []byte, aad string, file []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	// An empty file is still one piece, so that it cannot be told from a file cut off after its header.
	pieces := max(1, (len(file)+filePiece-1)/filePiece)
	if pieces > 0xffffffff {
		return nil, errors.New("file is too large")
	}
	out := make([]byte, 0, len(fileMagic)+filePrefix+len(file)+pieces*fileTagBytes)
	out = append(out, fileMagic...)
	prefix := make([]byte, filePrefix)
	if _, err = rand.Read(prefix); err != nil {
		return nil, err
	}
	out = append(out, prefix...)

	nonce := make([]byte, filePrefix+4)
	copy(nonce, prefix)
	// A zero byte ends the aad, so no aad can be mistaken for another one followed by an index.
	additional := make([]byte, len(aad)+6)
	copy(additional, aad)
	for i := 0; i < pieces; i++ {
		piece := file[min(i*filePiece, len(file)):min((i+1)*filePiece, len(file))]
		binary.BigEndian.PutUint32(nonce[filePrefix:], uint32(i))
		binary.BigEndian.PutUint32(additional[len(aad)+1:], uint32(i))
		additional[len(aad)+5] = 0
		if i == pieces-1 {
			additional[len(aad)+5] = 1
		}
		out = aead.Seal(out, nonce, piece, additional)
	}
	return out, nil
}

// SealFile seals one copy of a message's file (`variant`: the file itself or a picture's smaller copy) with a
// key of its own, and that key for the user with their epoch's key. `sealed` goes to the object store; keyCt
// is stored beside the message.
func SealFile(epochKey *Key, chatID, eventID, variant string, body []byte) (sealed []byte, keyCt string, err error) {
	aad := AttachmentAAD(chatID, eventID, variant)
	fileKey := make([]byte, 32)
	if _, err = rand.Read(fileKey); err != nil {
		return nil, "", err
	}
	if sealed, err = SealBytes(fileKey, aad, body); err != nil {
		return nil, "", err
	}
	keyCt, err = epochKey.Seal(aad, base64.RawURLEncoding.EncodeToString(fileKey))
	return sealed, keyCt, err
}

// OpenBytes is SealBytes' inverse, as openBytes in crypto.ts. Tests only: the backend never opens a file.
func OpenBytes(key []byte, aad string, sealed []byte) ([]byte, error) {
	header := len(fileMagic) + filePrefix
	if len(sealed) < header+fileTagBytes {
		return nil, errors.New("sealed file is cut short")
	}
	if string(sealed[:len(fileMagic)]) != string(fileMagic) {
		return nil, errors.New("not a sealed file")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	prefix, body := sealed[len(fileMagic):header], sealed[header:]
	sealedPiece := filePiece + fileTagBytes
	pieces := (len(body) + sealedPiece - 1) / sealedPiece
	var out []byte
	for i := 0; i < pieces; i++ {
		ct := body[i*sealedPiece : min((i+1)*sealedPiece, len(body))]
		nonce := binary.BigEndian.AppendUint32(append([]byte(nil), prefix...), uint32(i))
		additional := binary.BigEndian.AppendUint32(append([]byte(aad), 0), uint32(i))
		last := byte(0)
		if i == pieces-1 {
			last = 1
		}
		if out, err = aead.Open(out, nonce, ct, append(additional, last)); err != nil {
			return nil, err
		}
	}
	return out, nil
}
