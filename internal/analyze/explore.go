package analyze

import (
	"sort"
	"strings"
)

// Explorer answers questions about single folders and files for browsing:
// where else their content lies and what exists only there. It is built
// once per tree; all methods only read it.
type Explorer struct {
	T *Tree

	order  []int32 // file indexes sorted by content identity
	group  []int32 // file -> group (files with the same content)
	gStart []int32 // group g is order[gStart[g]:gStart[g+1]]
	gLCA   []int32 // lowest folder holding all files of a group, -1 if they span roots

	// Unique[d] and UniqueBytes[d] count the files below folder d whose
	// content exists nowhere outside d: what would be lost without d.
	Unique      []int32
	UniqueBytes []int64

	byExact   map[[32]byte][]int32
	byContent map[contentKey][]int32
	byName    map[string][]int32
}

// NewExplorer indexes the tree for browsing.
func NewExplorer(t *Tree) *Explorer {
	n := len(t.IDs)
	e := &Explorer{T: t, order: make([]int32, n), group: make([]int32, n)}
	for i := range e.order {
		e.order[i] = int32(i)
	}
	sort.Slice(e.order, func(a, b int) bool { return t.IDs[e.order[a]] < t.IDs[e.order[b]] })
	for i := 0; i < n; i++ {
		if i == 0 || t.IDs[e.order[i]] != t.IDs[e.order[i-1]] {
			e.gStart = append(e.gStart, int32(i))
		}
		e.group[e.order[i]] = int32(len(e.gStart) - 1)
	}
	e.gStart = append(e.gStart, int32(n))

	add := make([]int32, len(t.Dirs))
	addBytes := make([]int64, len(t.Dirs))
	e.gLCA = make([]int32, len(e.gStart)-1)
	for g := range e.gLCA {
		files := e.order[e.gStart[g]:e.gStart[g+1]]
		l := t.FileDir[files[0]]
		for _, f := range files[1:] {
			if l = t.lca(l, t.FileDir[f]); l < 0 {
				break
			}
		}
		e.gLCA[g] = int32(l)
		if l < 0 || t.IDs[files[0]] == "empty" {
			continue // a copy lies in another root; empty files hold nothing
		}
		add[l] += int32(len(files))
		addBytes[l] += t.Idx.Files[files[0]].Size * int64(len(files))
	}
	// Sum bottom-up, deepest folders first.
	byDepth := make([]int, len(t.Dirs))
	for i := range byDepth {
		byDepth[i] = i
	}
	sort.Slice(byDepth, func(a, b int) bool { return t.Dirs[byDepth[a]].Depth > t.Dirs[byDepth[b]].Depth })
	e.Unique, e.UniqueBytes = add, addBytes
	for _, d := range byDepth {
		if p := t.Dirs[d].Parent; p >= 0 {
			e.Unique[p] += e.Unique[d]
			e.UniqueBytes[p] += e.UniqueBytes[d]
		}
	}

	e.byExact = map[[32]byte][]int32{}
	e.byContent = map[contentKey][]int32{}
	e.byName = map[string][]int32{}
	for _, d := range t.Dirs {
		if d.Parent >= 0 {
			nn := NormName(d.Name)
			e.byName[nn] = append(e.byName[nn], int32(d.ID))
		}
		if d.Count == 0 {
			continue
		}
		e.byExact[d.Exact] = append(e.byExact[d.Exact], int32(d.ID))
		e.byContent[d.Content] = append(e.byContent[d.Content], int32(d.ID))
	}
	return e
}

// lca is the lowest common ancestor of two folders, -1 across roots.
func (t *Tree) lca(a, b int) int {
	da, db := t.Dirs[a], t.Dirs[b]
	if da.Root != db.Root {
		return -1
	}
	for da.Depth > db.Depth {
		da = t.Dirs[da.Parent]
	}
	for db.Depth > da.Depth {
		db = t.Dirs[db.Parent]
	}
	for da.ID != db.ID {
		da, db = t.Dirs[da.Parent], t.Dirs[db.Parent]
	}
	return da.ID
}

// within reports whether folder d is a or lies below a.
func (t *Tree) within(d, a int) bool { return d == a || t.IsAncestor(a, d) }

// Copies returns the other files with the same content as file f.
func (e *Explorer) Copies(f int) []int {
	g := e.group[f]
	if e.T.IDs[f] == "empty" {
		return nil
	}
	var out []int
	for _, o := range e.order[e.gStart[g]:e.gStart[g+1]] {
		if int(o) != f {
			out = append(out, int(o))
		}
	}
	return out
}

// CopyCount is len(Copies(f)) without building the list.
func (e *Explorer) CopyCount(f int) int {
	if e.T.IDs[f] == "empty" {
		return 0
	}
	g := e.group[f]
	return int(e.gStart[g+1]-e.gStart[g]) - 1
}

// SameKind tells how a folder equals another.
type SameKind int

// Same folder, by how much it matches.
const (
	SameExact SameKind = iota // same names, structure and content
	SameFiles                 // same files, renamed or sorted differently
)

// SameDir is another folder equal to the one asked about.
type SameDir struct {
	Dir  int
	Kind SameKind
}

// Same lists the folders equal to d (not its own wrappers or contents).
func (e *Explorer) Same(d int) []SameDir {
	t := e.T
	dd := t.Dirs[d]
	if dd.Count == 0 {
		return nil
	}
	seen := map[int]bool{d: true}
	var out []SameDir
	addAll := func(list []int32, kind SameKind) {
		for _, c := range list {
			ci := int(c)
			if seen[ci] || t.within(ci, d) || t.within(d, ci) {
				continue
			}
			seen[ci] = true
			out = append(out, SameDir{ci, kind})
		}
	}
	addAll(e.byExact[dd.Exact], SameExact)
	addAll(e.byContent[dd.Content], SameFiles)
	// A folder that holds nothing but another listed one is a wrapper
	// around it: show only the inner one, the real match.
	wraps := map[int]bool{}
	for _, s := range out {
		if p := t.Dirs[s.Dir].Parent; p >= 0 {
			wraps[p] = true
		}
	}
	res := out[:0]
	for _, s := range out {
		if !wraps[s.Dir] {
			res = append(res, s)
		}
	}
	return res
}

// Overlap is another folder holding files of the one asked about.
type Overlap struct {
	Dir         int
	Shared      int   // files of the asked folder found in Dir
	SharedBytes int64 // their bytes
}

// Overlaps returns, for folder d, the other folders that hold copies of its
// files, and how many of d's files (empty ones left out) were considered.
// Folders containing d are left out, as are those inside d.
func (e *Explorer) Overlaps(d int) (list []Overlap, considered int) {
	t := e.T
	above := map[int]bool{}
	for p := d; p >= 0; p = t.Dirs[p].Parent {
		above[p] = true
	}
	type acc struct {
		n    int
		b    int64
		last int
	}
	m := map[int]*acc{}
	files, _ := t.SubtreeFiles(d)
	for _, f := range files {
		if t.IDs[f] == "empty" {
			continue
		}
		considered++
		g := e.group[f]
		if e.gStart[g+1]-e.gStart[g] == 1 {
			continue
		}
		size := t.Idx.Files[f].Size
		for _, o := range e.order[e.gStart[g]:e.gStart[g+1]] {
			c := t.FileDir[o]
			if t.within(c, d) {
				continue
			}
			for ; c >= 0 && !above[c]; c = t.Dirs[c].Parent {
				a := m[c]
				if a == nil {
					a = &acc{last: -1}
					m[c] = a
				}
				if a.last == f {
					break // this copy's folders are counted already
				}
				a.last = f
				a.n++
				a.b += size
			}
		}
	}
	for c, a := range m {
		list = append(list, Overlap{Dir: c, Shared: a.n, SharedBytes: a.b})
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].Shared != list[j].Shared {
			return list[i].Shared > list[j].Shared
		}
		return t.Dirs[list[i].Dir].Count < t.Dirs[list[j].Dir].Count
	})
	return list, considered
}

// ContainedIn picks from overlaps the innermost folders that hold all of
// d's files.
func (e *Explorer) ContainedIn(list []Overlap, considered int, skip map[int]bool) []Overlap {
	t := e.T
	full := map[int]bool{}
	for _, o := range list {
		if o.Shared == considered && considered > 0 {
			full[o.Dir] = true
		}
	}
	hasInner := map[int]bool{}
	for c := range full {
		for p := t.Dirs[c].Parent; p >= 0; p = t.Dirs[p].Parent {
			hasInner[p] = true
		}
	}
	var out []Overlap
	for _, o := range list {
		if full[o.Dir] && !hasInner[o.Dir] && !skip[o.Dir] {
			out = append(out, o)
		}
	}
	sort.Slice(out, func(i, j int) bool { return t.Dirs[out[i].Dir].Count < t.Dirs[out[j].Dir].Count })
	return out
}

// Similar picks from overlaps the folders most like d, by the share of
// files the two have in common (Jaccard), best first.
func (e *Explorer) Similar(list []Overlap, considered int, skip map[int]bool, limit int) []Overlap {
	t := e.T
	type scored struct {
		o Overlap
		s float64
	}
	// Leave out what only repeats a folder already listed: the folders
	// around it and its parts.
	related := map[int]bool{}
	for d := range skip {
		for p := t.Dirs[d].Parent; p >= 0; p = t.Dirs[p].Parent {
			related[p] = true
		}
	}
	shared := map[int]int{}
	for _, o := range list {
		shared[o.Dir] = o.Shared
	}
	// A folder whose overlap all comes from one subfolder is a wrapper.
	wrapper := map[int]bool{}
	for _, o := range list {
		if p := t.Dirs[o.Dir].Parent; p >= 0 && shared[p] == o.Shared {
			wrapper[p] = true
		}
	}
	inside := func(d int) bool {
		for p := t.Dirs[d].Parent; p >= 0; p = t.Dirs[p].Parent {
			if skip[p] {
				return true
			}
		}
		return false
	}
	var all []scored
	for _, o := range list {
		if skip[o.Dir] || related[o.Dir] || wrapper[o.Dir] || inside(o.Dir) {
			continue
		}
		union := considered + t.Dirs[o.Dir].Count - o.Shared
		if union <= 0 {
			continue
		}
		s := float64(o.Shared) / float64(union)
		if s >= 0.05 {
			all = append(all, scored{o, s})
		}
	}
	sort.Slice(all, func(i, j int) bool { return all[i].s > all[j].s })
	var out []Overlap
	for _, x := range all {
		if len(out) == limit {
			break
		}
		out = append(out, x.o)
	}
	return out
}

// OnlyHere returns the files below d whose content exists nowhere outside
// d, with their path relative to d (at most limit of them).
func (e *Explorer) OnlyHere(d, limit int) (files []int, rel []string) {
	t := e.T
	all, allRel := t.SubtreeFiles(d)
	for i, f := range all {
		if t.IDs[f] == "empty" {
			continue
		}
		l := int(e.gLCA[e.group[f]])
		if l >= 0 && t.within(l, d) {
			if len(files) == limit {
				break
			}
			files = append(files, f)
			rel = append(rel, allRel[i])
		}
	}
	return files, rel
}

// SameName lists other folders named like d (case and Unicode form aside).
func (e *Explorer) SameName(d int) []int {
	var out []int
	for _, c := range e.byName[NormName(e.T.Dirs[d].Name)] {
		if int(c) != d {
			out = append(out, int(c))
		}
	}
	return out
}

// Search finds folders whose name contains q, biggest first.
func (e *Explorer) Search(q string, limit int) []int {
	q = NormName(strings.TrimSpace(q))
	if q == "" {
		return nil
	}
	var out []int
	for name, list := range e.byName {
		if strings.Contains(name, q) {
			for _, d := range list {
				out = append(out, int(d))
			}
		}
	}
	t := e.T
	sort.Slice(out, func(i, j int) bool { return t.Dirs[out[i]].Bytes > t.Dirs[out[j]].Bytes })
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}
