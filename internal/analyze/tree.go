// Package analyze builds the folder tree from an index and finds folders
// that are identical or similar. It works only on the index, never on the
// files themselves.
package analyze

import (
	"crypto/sha256"
	"encoding/binary"
	"sort"
	"strings"

	"golang.org/x/text/unicode/norm"

	"github.com/taumi007/twintree/internal/index"
)

// Dir is one folder below a root (the root itself has Path "").
type Dir struct {
	ID       int
	Root     int
	Path     string // relative, '/' separated
	Name     string
	Parent   int // -1 for a root
	Depth    int
	Children []int
	Files    []int // direct files, indexes into Index.Files

	Count int   // files in the whole subtree
	Bytes int64 // bytes in the whole subtree

	// Exact is equal for two folders whose subtrees have the same names
	// (after Unicode and case normalization), structure and contents.
	Exact [32]byte
	// Content is equal for two folders holding the same multiset of file
	// contents, regardless of names and structure.
	Content contentKey
}

type contentKey struct {
	a, b  uint64
	count int
	bytes int64
}

// Tree is the folder tree of all roots in an index.
type Tree struct {
	Idx     *index.Index
	Dirs    []*Dir
	FileDir []int    // folder of each file
	IDs     []string // content identity of each file
}

// NormName makes names comparable across systems: macOS stores umlauts
// decomposed (NFD), Windows composed (NFC), and both ignore case.
func NormName(s string) string {
	return strings.ToLower(norm.NFC.String(s))
}

// Build creates the tree and computes the folder hashes bottom-up.
func Build(idx *index.Index) *Tree {
	t := &Tree{Idx: idx, FileDir: make([]int, len(idx.Files)), IDs: make([]string, len(idx.Files))}
	type key struct {
		root int
		path string
	}
	byPath := map[key]int{}
	var ensure func(root int, p string) int
	ensure = func(root int, p string) int {
		if id, ok := byPath[key{root, p}]; ok {
			return id
		}
		d := &Dir{Root: root, Path: p, Parent: -1}
		if p != "" {
			parentPath, name := "", p
			if i := strings.LastIndexByte(p, '/'); i >= 0 {
				parentPath, name = p[:i], p[i+1:]
			}
			d.Name = name
			d.Parent = ensure(root, parentPath) // may append parents first
		}
		d.ID = len(t.Dirs)
		t.Dirs = append(t.Dirs, d)
		byPath[key{root, p}] = d.ID
		if d.Parent >= 0 {
			parent := t.Dirs[d.Parent]
			parent.Children = append(parent.Children, d.ID)
			d.Depth = parent.Depth + 1
		}
		return d.ID
	}
	for r := range idx.Roots {
		ensure(r, "")
	}
	for i := range idx.Files {
		f := &idx.Files[i]
		dir := ""
		if j := strings.LastIndexByte(f.Path, '/'); j >= 0 {
			dir = f.Path[:j]
		}
		id := ensure(f.Root, dir)
		t.FileDir[i] = id
		t.Dirs[id].Files = append(t.Dirs[id].Files, i)
		t.IDs[i] = f.ID()
	}

	order := make([]int, len(t.Dirs))
	for i := range order {
		order[i] = i
	}
	sort.Slice(order, func(a, b int) bool { return t.Dirs[order[a]].Depth > t.Dirs[order[b]].Depth })

	type entry struct {
		kind byte
		name string
		hash []byte
	}
	for _, id := range order {
		d := t.Dirs[id]
		entries := make([]entry, 0, len(d.Files)+len(d.Children))
		for _, fi := range d.Files {
			f := &idx.Files[fi]
			d.Count++
			d.Bytes += f.Size
			a, b := idHash(t.IDs[fi])
			d.Content.a += a
			d.Content.b += b
			name := f.Path
			if j := strings.LastIndexByte(name, '/'); j >= 0 {
				name = name[j+1:]
			}
			entries = append(entries, entry{'f', NormName(name), []byte(t.IDs[fi])})
		}
		for _, ci := range d.Children {
			c := t.Dirs[ci]
			if c.Count == 0 {
				continue // empty folders do not make two trees different
			}
			d.Count += c.Count
			d.Bytes += c.Bytes
			d.Content.a += c.Content.a
			d.Content.b += c.Content.b
			entries = append(entries, entry{'d', NormName(c.Name), c.Exact[:]})
		}
		d.Content.count = d.Count
		d.Content.bytes = d.Bytes
		sort.Slice(entries, func(a, b int) bool {
			if entries[a].name != entries[b].name {
				return entries[a].name < entries[b].name
			}
			return entries[a].kind < entries[b].kind
		})
		h := sha256.New()
		for _, e := range entries {
			h.Write([]byte{e.kind})
			h.Write([]byte(e.name))
			h.Write([]byte{0})
			h.Write(e.hash)
			h.Write([]byte{0})
		}
		copy(d.Exact[:], h.Sum(nil))
	}
	return t
}

// idHash maps a content identity to 128 bits. Folder content keys are sums
// of these, which makes them independent of order and structure.
func idHash(id string) (uint64, uint64) {
	s := sha256.Sum256([]byte(id))
	return binary.LittleEndian.Uint64(s[:8]), binary.LittleEndian.Uint64(s[8:16])
}

// Display returns the full path of a folder for people.
func (t *Tree) Display(id int) string {
	d := t.Dirs[id]
	return JoinDisplay(t.Idx.Roots[d.Root], d.Path)
}

// JoinDisplay joins a root and a '/' separated relative path the way the
// root is written (Windows paths with backslashes).
func JoinDisplay(root, rel string) string {
	if rel == "" {
		return root
	}
	if strings.Contains(root, `\`) {
		return strings.TrimRight(root, `\`) + `\` + strings.ReplaceAll(rel, "/", `\`)
	}
	return strings.TrimRight(root, "/") + "/" + rel
}

// SplitDisplay is the inverse of JoinDisplay: if p lies in root, it returns
// the relative path ('/' separated).
func SplitDisplay(root, p string) (string, bool) {
	if p == root {
		return "", true
	}
	sep := "/"
	if strings.Contains(root, `\`) {
		sep = `\`
	}
	prefix := strings.TrimRight(root, sep) + sep
	if !strings.HasPrefix(p, prefix) {
		return "", false
	}
	return strings.ReplaceAll(p[len(prefix):], sep, "/"), true
}

// IsAncestor reports whether a is a (strict) ancestor of b.
func (t *Tree) IsAncestor(a, b int) bool {
	da, db := t.Dirs[a], t.Dirs[b]
	if da.Root != db.Root || da.Depth >= db.Depth {
		return false
	}
	for db.Depth > da.Depth {
		db = t.Dirs[db.Parent]
	}
	return db.ID == da.ID
}

// SubtreeFiles returns all files below a folder with their path relative to
// it ('/' separated, original spelling).
func (t *Tree) SubtreeFiles(id int) (files []int, rel []string) {
	var walk func(id int, prefix string)
	walk = func(id int, prefix string) {
		d := t.Dirs[id]
		for _, fi := range d.Files {
			p := t.Idx.Files[fi].Path
			if j := strings.LastIndexByte(p, '/'); j >= 0 {
				p = p[j+1:]
			}
			files = append(files, fi)
			rel = append(rel, prefix+p)
		}
		for _, c := range d.Children {
			walk(c, prefix+t.Dirs[c].Name+"/")
		}
	}
	walk(id, "")
	return files, rel
}
