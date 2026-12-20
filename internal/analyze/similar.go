package analyze

import (
	"sort"
)

// maxOccurrences skips file contents that occur more often than this when
// looking for similar folders: such files (templates, icons, licences) say
// little about whether two folders are versions of each other and would
// make the search quadratic.
const maxOccurrences = 64

// Pair is two folders that share much of their content without being
// copies.
type Pair struct {
	A, B        int
	Shared      int64   // bytes of content found in both at the same depth
	SharedCount int     // files found in both
	Similarity  float64 // shared / union, by bytes
}

// Similar finds folder pairs whose content overlaps by at least
// opt.MinSimilar. Candidates come from files that occur in both: for each
// pair of equal files, the folders at the same height above them are
// compared, up to their common ancestor. Folders where only part moved one
// level deeper therefore still match on the rest.
func (t *Tree) Similar(opt Options) []Pair {
	pairs, _ := t.similar(opt)
	return pairs
}

func pairKey(a, b int) uint64 {
	if a > b {
		a, b = b, a
	}
	return uint64(a)<<32 | uint64(b)
}

// similar returns the reported pairs and every pair above the threshold
// (copies included), which decides what is implied by a parent.
func (t *Tree) similar(opt Options) ([]Pair, map[uint64]Pair) {
	byID := map[string][]int{}
	for i := range t.Idx.Files {
		f := &t.Idx.Files[i]
		if !f.Hashed() || f.Size == 0 {
			continue
		}
		byID[t.IDs[i]] = append(byID[t.IDs[i]], i)
	}
	type acc struct {
		shared int64
		count  int
	}
	pairs := map[uint64]*acc{}
	for _, occ := range byID {
		if len(occ) < 2 || len(occ) > maxOccurrences {
			continue
		}
		size := t.Idx.Files[occ[0]].Size
		for i := 0; i < len(occ); i++ {
			for j := i + 1; j < len(occ); j++ {
				a, b := t.FileDir[occ[i]], t.FileDir[occ[j]]
				for a >= 0 && b >= 0 && a != b {
					if !t.IsAncestor(a, b) && !t.IsAncestor(b, a) {
						k := pairKey(a, b)
						p := pairs[k]
						if p == nil {
							p = &acc{}
							pairs[k] = p
						}
						p.shared += size
						p.count++
					}
					a, b = t.Dirs[a].Parent, t.Dirs[b].Parent
				}
			}
		}
	}

	similar := map[uint64]Pair{}
	for k, p := range pairs {
		a, b := int(k>>32), int(k&0xffffffff)
		da, db := t.Dirs[a], t.Dirs[b]
		if da.Bytes < opt.MinBytes || db.Bytes < opt.MinBytes {
			continue
		}
		shared := p.shared
		if m := min(da.Bytes, db.Bytes); shared > m {
			shared = m // a file present twice on one side is counted once
		}
		union := da.Bytes + db.Bytes - shared
		if union <= 0 {
			continue
		}
		sim := float64(shared) / float64(union)
		if sim < opt.MinSimilar {
			continue
		}
		similar[k] = Pair{A: a, B: b, Shared: shared, SharedCount: p.count, Similarity: sim}
	}

	var out []Pair
	for _, p := range similar {
		da, db := t.Dirs[p.A], t.Dirs[p.B]
		// Copies are listed as duplicates already.
		if da.Exact == db.Exact || da.Content == db.Content {
			continue
		}
		// Only the topmost pair: if the parents are similar too, the pair
		// is part of that comparison.
		if pa, pb := da.Parent, db.Parent; pa >= 0 && pb >= 0 && pa != pb {
			if _, ok := similar[pairKey(pa, pb)]; ok {
				continue
			}
		}
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Shared != out[j].Shared {
			return out[i].Shared > out[j].Shared
		}
		return out[i].A < out[j].A
	})
	if opt.MaxPairs > 0 && len(out) > opt.MaxPairs {
		out = out[:opt.MaxPairs]
	}
	return out, similar
}

// Diff is the file-level comparison of two folders.
type Diff struct {
	Same    []string // same relative path, same content
	Changed []string // same relative path, different content
	Moved   []Move   // same content, different path
	OnlyA   []string
	OnlyB   []string
	BytesA  int64 // bytes only in A (incl. A's side of changed files)
	BytesB  int64
}

// Move is a file found under another path on the other side.
type Move struct{ A, B string }

// AContainsB reports whether every file of B is also in A (possibly moved).
func (d *Diff) AContainsB() bool { return len(d.OnlyB) == 0 && len(d.Changed) == 0 }

// BContainsA reports whether every file of A is also in B.
func (d *Diff) BContainsA() bool { return len(d.OnlyA) == 0 && len(d.Changed) == 0 }

// Compare lists how two folders differ, file by file. Paths are compared
// after Unicode and case normalization.
func (t *Tree) Compare(a, b int) Diff {
	fa, ra := t.SubtreeFiles(a)
	fb, rb := t.SubtreeFiles(b)
	type side struct {
		byPath map[string]int // normalized rel path -> position
		byID   map[string][]int
		used   []bool
	}
	mk := func(files []int, rel []string) side {
		s := side{byPath: map[string]int{}, byID: map[string][]int{}, used: make([]bool, len(files))}
		for i, fi := range files {
			s.byPath[NormName(rel[i])] = i
			s.byID[t.IDs[fi]] = append(s.byID[t.IDs[fi]], i)
		}
		return s
	}
	sa, sb := mk(fa, ra), mk(fb, rb)
	var d Diff
	for i, fi := range fa {
		j, ok := sb.byPath[NormName(ra[i])]
		if !ok {
			continue
		}
		sa.used[i], sb.used[j] = true, true
		if t.IDs[fi] == t.IDs[fb[j]] {
			d.Same = append(d.Same, ra[i])
		} else {
			d.Changed = append(d.Changed, ra[i])
			d.BytesA += t.Idx.Files[fi].Size
			d.BytesB += t.Idx.Files[fb[j]].Size
		}
	}
	for i, fi := range fa {
		if sa.used[i] {
			continue
		}
		moved := false
		for _, j := range sb.byID[t.IDs[fi]] {
			if !sb.used[j] {
				sa.used[i], sb.used[j] = true, true
				d.Moved = append(d.Moved, Move{ra[i], rb[j]})
				moved = true
				break
			}
		}
		if !moved {
			d.OnlyA = append(d.OnlyA, ra[i])
			d.BytesA += t.Idx.Files[fi].Size
		}
	}
	for j, fj := range fb {
		if !sb.used[j] {
			d.OnlyB = append(d.OnlyB, rb[j])
			d.BytesB += t.Idx.Files[fj].Size
		}
	}
	return d
}
