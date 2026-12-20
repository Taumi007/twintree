package scan

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sync/atomic"
)

// Entry is one file found by Walk.
type Entry struct {
	Rel  string // relative to the walked folder, '/' separated
	Abs  string
	Size int64
}

// Walk lists the files below dir with the same rules as a scan (excluded
// names and symlinks skipped). Any error aborts: it is used to check a
// folder before it is moved, where an incomplete listing must not pass.
func Walk(ctx context.Context, dir string, excludes []string) ([]Entry, error) {
	m := newMatcher(append([]string{TrashDir}, excludes...))
	var out []Entry
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if p == dir {
			return nil
		}
		if m.match(d.Name()) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil // directories are walked, symlinks and devices skipped
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		out = append(out, Entry{Rel: filepath.ToSlash(rel), Abs: p, Size: info.Size()})
		return nil
	})
	return out, err
}

// HashFile returns the SHA-256 of a file as stored in the index.
func HashFile(ctx context.Context, path string, done *atomic.Int64) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	buf := make([]byte, 1<<20)
	for {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		n, err := f.Read(buf)
		h.Write(buf[:n])
		if done != nil {
			done.Add(int64(n))
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
