// Package index holds the on-disk scan result: every file of every scanned
// root with its size and, where it was needed, a content hash. The index is
// written once by the scanner (on a PC via SMB, or later on the NAS itself)
// and everything else works offline on it.
package index

import (
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

// FormatVersion changes whenever the meaning of stored fields changes.
const FormatVersion = 1

// File is one regular file below a root.
type File struct {
	Root int    `json:"r"`
	Path string `json:"p"` // relative to the root, '/' separated, as on disk
	Size int64  `json:"s"`
	// MTime is only used to decide whether a cached hash is still valid;
	// it is never used to compare files (the NAS copies lost their dates).
	MTime int64 `json:"m"`
	// Partial is a hash of size, first and last 64 KiB. Set only for large
	// files that share their size with another file.
	Partial string `json:"ph,omitempty"`
	// Full is the SHA-256 of the whole content. Set only where it was needed
	// to tell candidates apart (or for every file with scan -full).
	Full string `json:"fh,omitempty"`
	// Err is set when the file could not be read; it then never matches.
	Err string `json:"e,omitempty"`
}

// Index is the result of one scan.
type Index struct {
	Version  int       `json:"version"`
	Tool     string    `json:"tool"`
	Created  time.Time `json:"created"`
	Host     string    `json:"host"`
	Roots    []string  `json:"roots"`
	FullHash bool      `json:"full_hash,omitempty"`
	Excludes []string  `json:"excludes,omitempty"` // name patterns skipped by the scan
	Files    []File    `json:"files"`
	Errors   []string  `json:"errors,omitempty"`
	// HashedBytes is how much content was read in this scan (not cached).
	HashedBytes int64 `json:"hashed_bytes"`
	// Remote is the NAS (host) the scan ran on over SSH, RemoteRoots the
	// roots as paths on the NAS. Roots then hold the paths under which the
	// same folders are reachable from this computer (or the NAS paths, if
	// the user has not given one yet).
	Remote      string   `json:"remote,omitempty"`
	RemoteRoots []string `json:"remote_roots,omitempty"`
	// Incomplete marks a scan that was cancelled. Its hashes can be reused
	// by the next scan, but it cannot be analysed.
	Incomplete bool `json:"incomplete,omitempty"`
}

// ID returns a content identity: two files have the same ID exactly when the
// scan determined that their content is identical. Files that were never
// hashed got that way because no other file can match them, so their ID is
// unique by construction.
func (f *File) ID() string {
	switch {
	case f.Err != "":
		return "x:" + strconv.Itoa(f.Root) + ":" + f.Path
	case f.Size == 0:
		return "empty"
	case f.Full != "":
		return f.Full
	case f.Partial != "":
		return "p:" + strconv.FormatInt(f.Size, 10) + ":" + f.Partial
	default:
		return "u:" + strconv.Itoa(f.Root) + ":" + f.Path
	}
}

// Hashed reports whether the file's ID can equal another file's ID.
func (f *File) Hashed() bool {
	return f.Err == "" && (f.Size == 0 || f.Full != "")
}

// Save writes the index gzip-compressed, atomically.
func Save(path string, idx *Index) error {
	tmp := path + ".tmp"
	out, err := os.Create(tmp)
	if err != nil {
		return err
	}
	zw := gzip.NewWriter(out)
	enc := json.NewEncoder(zw)
	if err := enc.Encode(idx); err != nil {
		out.Close()
		os.Remove(tmp)
		return err
	}
	if err := zw.Close(); err != nil {
		out.Close()
		os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, path)
}

// Load reads an index written by Save.
func Load(path string) (*Index, error) {
	in, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer in.Close()
	idx, err := Read(in)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.Base(path), err)
	}
	return idx, nil
}

// Read decodes an index from the gzip stream Save writes.
func Read(r io.Reader) (*Index, error) {
	zr, err := gzip.NewReader(r)
	if err != nil {
		return nil, fmt.Errorf("keine twintree-Indexdatei: %w", err)
	}
	var idx Index
	if err := json.NewDecoder(zr).Decode(&idx); err != nil {
		return nil, err
	}
	if idx.Version != FormatVersion {
		return nil, fmt.Errorf("Indexformat %d wird nicht unterstützt (erwartet %d)", idx.Version, FormatVersion)
	}
	return &idx, nil
}
