package analyze

import (
	"container/heap"
	"errors"
	"path"
	"sort"
	"strings"
)

// Protection marks the folders the user wants to keep for sure (their
// "main collection") and everything below them.
type Protection struct {
	in       []bool // folder is protected or lies in a protected folder
	contains []bool // folder holds a protected folder
}

// Protect computes the protection for the given folders.
func (t *Tree) Protect(dirs []int) Protection {
	p := Protection{in: make([]bool, len(t.Dirs)), contains: make([]bool, len(t.Dirs))}
	for _, d := range dirs {
		p.in[d] = true
		for c := t.Dirs[d].Parent; c >= 0; c = t.Dirs[c].Parent {
			p.contains[c] = true
		}
	}
	// Parents are created before their children, so IDs go top-down.
	for _, d := range t.Dirs {
		if d.Parent >= 0 && p.in[d.Parent] {
			p.in[d.ID] = true
		}
	}
	return p
}

// In reports whether folder d is protected.
func (p Protection) In(d int) bool { return d < len(p.in) && p.in[d] }

// Touches reports whether removing d would remove protected files.
func (p Protection) Touches(d int) bool { return p.In(d) || (d < len(p.contains) && p.contains[d]) }

// Removal is a folder that can go without losing any content.
type Removal struct {
	Dir    int
	KeptIn int // folder holding a copy of its largest file, after all removals
}

type candHeap struct {
	t     *Tree
	score func(int) int
	ids   []int
}

func (h candHeap) Len() int { return len(h.ids) }
func (h candHeap) Less(i, j int) bool {
	a, b := h.t.Dirs[h.ids[i]], h.t.Dirs[h.ids[j]]
	if a.Bytes != b.Bytes {
		return a.Bytes > b.Bytes
	}
	if sa, sb := h.score(a.ID), h.score(b.ID); sa != sb {
		return sa > sb
	}
	return a.ID < b.ID
}
func (h candHeap) Swap(i, j int) { h.ids[i], h.ids[j] = h.ids[j], h.ids[i] }
func (h *candHeap) Push(x any)   { h.ids = append(h.ids, x.(int)) }
func (h *candHeap) Pop() any {
	n := len(h.ids)
	x := h.ids[n-1]
	h.ids = h.ids[:n-1]
	return x
}

// Removable picks folders that can all be removed together while every
// file content stays at least once somewhere else: the biggest first, and
// among equal ones the one that looks most like a copy (higher score).
// Protected folders and folders holding them are never picked.
func (e *Explorer) Removable(prot Protection, score func(d int) int) []Removal {
	t := e.T
	remaining := make([]int32, len(e.gStart)-1)
	for g := range remaining {
		remaining[g] = e.gStart[g+1] - e.gStart[g]
	}
	h := &candHeap{t: t, score: score}
	var seed func(d int)
	seed = func(d int) {
		dd := t.Dirs[d]
		if dd.Count == 0 || prot.In(d) {
			return
		}
		if dd.Parent < 0 || prot.Touches(d) || e.Unique[d] > 0 {
			for _, c := range dd.Children {
				seed(c)
			}
			return
		}
		h.ids = append(h.ids, d)
	}
	for _, d := range t.Dirs {
		if d.Parent < 0 {
			seed(d.ID)
		}
	}
	heap.Init(h)

	removed := map[int]bool{}
	var out []Removal
	cnt := map[int32]int32{}
	for h.Len() > 0 {
		d := heap.Pop(h).(int)
		files, _ := t.SubtreeFiles(d)
		clear(cnt)
		for _, f := range files {
			if t.IDs[f] != "empty" {
				cnt[e.group[f]]++
			}
		}
		ok := true
		for g, n := range cnt {
			if remaining[g]-n < 1 {
				ok = false
				break
			}
		}
		if !ok {
			// Its copies went with a bigger folder; parts of it may still go.
			for _, c := range t.Dirs[d].Children {
				if t.Dirs[c].Count > 0 {
					heap.Push(h, c)
				}
			}
			continue
		}
		for g, n := range cnt {
			remaining[g] -= n
		}
		removed[d] = true
		out = append(out, Removal{Dir: d, KeptIn: -1})
	}

	gone := func(dir int) bool {
		for c := dir; c >= 0; c = t.Dirs[c].Parent {
			if removed[c] {
				return true
			}
		}
		return false
	}
	for i := range out {
		files, _ := t.SubtreeFiles(out[i].Dir)
		big := -1
		for _, f := range files {
			if t.IDs[f] != "empty" && (big < 0 || t.Idx.Files[f].Size > t.Idx.Files[big].Size) {
				big = f
			}
		}
		if big < 0 {
			continue
		}
		for _, o := range e.Copies(big) {
			if !gone(t.FileDir[o]) {
				out[i].KeptIn = t.FileDir[o]
				break
			}
		}
	}
	return out
}

// CheckRemoval makes sure that removing all the given folders together
// keeps every file content at least once and touches no protected folder.
func (e *Explorer) CheckRemoval(dirs []int, prot Protection) error {
	t := e.T
	in := map[int]bool{}
	for _, d := range dirs {
		if prot.Touches(d) {
			return errors.New(t.Display(d) + " liegt im geschützten Hauptbestand oder enthält ihn")
		}
		in[d] = true
	}
	cnt := map[int32]int32{}
	for _, d := range dirs {
		// A folder inside another selected one is counted with it.
		nested := false
		for p := t.Dirs[d].Parent; p >= 0; p = t.Dirs[p].Parent {
			if in[p] {
				nested = true
				break
			}
		}
		if nested {
			continue
		}
		files, _ := t.SubtreeFiles(d)
		for _, f := range files {
			if t.IDs[f] != "empty" {
				cnt[e.group[f]]++
			}
		}
	}
	for g, n := range cnt {
		if e.gStart[g+1]-e.gStart[g]-n < 1 {
			f := e.order[e.gStart[g]]
			return errors.New("dann gäbe es " + JoinDisplay(t.Idx.Roots[t.Idx.Files[f].Root], t.Idx.Files[f].Path) +
				" nirgends mehr – die Liste ist veraltet, bitte neu laden")
		}
	}
	return nil
}

// MissingDir is a folder with files whose content is not in the protected
// folders.
type MissingDir struct {
	Dir   int
	Files int
	Bytes int64
}

// MissingFrom lists the folders holding content that the protected folders
// lack (biggest first, at most limit), and the total of that content
// counted once per content.
func (e *Explorer) MissingFrom(prot Protection, limit int) (dirs []MissingDir, files int, bytes int64) {
	t := e.T
	per := map[int]*MissingDir{}
	for g := 0; g+1 < len(e.gStart); g++ {
		occ := e.order[e.gStart[g]:e.gStart[g+1]]
		if t.IDs[occ[0]] == "empty" {
			continue
		}
		have := false
		for _, f := range occ {
			if prot.In(t.FileDir[f]) {
				have = true
				break
			}
		}
		if have {
			continue
		}
		size := t.Idx.Files[occ[0]].Size
		files++
		bytes += size
		for _, f := range occ {
			d := t.FileDir[f]
			m := per[d]
			if m == nil {
				m = &MissingDir{Dir: d}
				per[d] = m
			}
			m.Files++
			m.Bytes += size
		}
	}
	for _, m := range per {
		dirs = append(dirs, *m)
	}
	sort.Slice(dirs, func(i, j int) bool { return dirs[i].Bytes > dirs[j].Bytes })
	if len(dirs) > limit {
		dirs = dirs[:limit]
	}
	return dirs, files, bytes
}

// TypeStat is the space taken by one kind of file.
type TypeStat struct {
	Ext       string
	Files     int
	Bytes     int64
	Redundant int64 // bytes of copies beyond the first of each content
}

// Types sums up the files by extension, biggest first.
func (e *Explorer) Types(limit int) []TypeStat {
	t := e.T
	m := map[string]*TypeStat{}
	get := func(f int) *TypeStat {
		ext := strings.ToLower(path.Ext(t.Idx.Files[f].Path))
		if ext == "" || len(ext) > 8 {
			ext = "(ohne)"
		}
		s := m[ext]
		if s == nil {
			s = &TypeStat{Ext: ext}
			m[ext] = s
		}
		return s
	}
	for f := range t.Idx.Files {
		s := get(f)
		s.Files++
		s.Bytes += t.Idx.Files[f].Size
	}
	for g := 0; g+1 < len(e.gStart); g++ {
		n := e.gStart[g+1] - e.gStart[g]
		f := int(e.order[e.gStart[g]])
		if n > 1 && t.IDs[f] != "empty" {
			get(f).Redundant += t.Idx.Files[f].Size * int64(n-1)
		}
	}
	out := make([]TypeStat, 0, len(m))
	for _, s := range m {
		out = append(out, *s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Bytes > out[j].Bytes })
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}
