// Package core is the Go half of ConnectChats' public core: the code that seals what the service stores
// (package seal), keeps the keys it seals with (package epochs) and names the plain-text tables that are
// emptied (package prune). The services are built from this module at a fixed commit and report the digest
// below, so the code they run can be compared with a checkout of this repository.
package core

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"io/fs"
	"sort"
	"strings"
)

// The module's own source, as the binary was built from it.
//
//go:embed digest.go seal/*.go epochs/*.go prune/*.go
var source embed.FS

// Files lists the files the digest is over: every Go file of the module that a service runs, by its path
// in go/. Tests are not part of what runs.
func Files() []string {
	var files []string
	_ = fs.WalkDir(source, ".", func(path string, entry fs.DirEntry, err error) error {
		if err == nil && !entry.IsDir() && strings.HasSuffix(path, ".go") && !strings.HasSuffix(path, "_test.go") {
			files = append(files, path)
		}
		return nil
	})
	sort.Strings(files)
	return files
}

// Digest is one SHA-256 over those files, made as the TypeScript half's is (gateway/version.ts,
// scripts/digest.mjs): the hash of one line "path\0sha256(file)\n" per file, sorted by path. `go run
// ./cmd/digest` in a checkout of go/ prints the same value for that checkout. It is the service's own word:
// a changed service could report any digest.
func Digest() string {
	var lines strings.Builder
	for _, path := range Files() {
		data, _ := source.ReadFile(path)
		sum := sha256.Sum256(data)
		lines.WriteString(path + "\x00" + hex.EncodeToString(sum[:]) + "\n")
	}
	total := sha256.Sum256([]byte(lines.String()))
	return hex.EncodeToString(total[:])
}
