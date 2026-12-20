package analyze

import (
	"sort"
)

// Kind tells how two folders in a group agree.
type Kind int

const (
	// Identical folders have the same names, structure and contents.
	Identical Kind = iota
	// SameContent folders hold the same files, but renamed or arranged
	// differently.
	SameContent
)

// Group is a set of folders that are copies of each other.
type Group struct {
	Kind  Kind
	Dirs  []int
	Count int   // files per copy
	Bytes int64 // bytes per copy
}

// Reclaimable is what deleting all copies but one would free.
func (g *Group) Reclaimable() int64 { return g.Bytes * int64(len(g.Dirs)-1) }

// Options for the analysis.
type Options struct {
	MinBytes   int64   // ignore folders smaller than this
	MinSimilar float64 // report similar folders from this similarity on (0..1)
	MaxPairs   int     // limit of similar pairs to report
}

// Duplicates returns the groups of identical and same-content folders,
// largest savings first. Only the topmost copies are reported: if two
// folders are copies, their matching subfolders are not listed again.
func (t *Tree) Duplicates(opt Options) []Group {
	groups, _ := t.Analyze(opt)
	return groups
}

// Analyze returns the duplicate groups and the similar pairs. A group whose
// folders sit in folders that are similar to each other is left out: it is
// part of that comparison (an unchanged subfolder of two versions).
func (t *Tree) Analyze(opt Options) ([]Group, []Pair) {
	pairs, similar := t.similar(opt)
	var groups []Group
	for _, g := range t.duplicates(opt) {
		if !t.insideSimilar(g.Dirs, similar) {
			groups = append(groups, g)
		}
	}
	return groups, pairs
}

func (t *Tree) insideSimilar(members []int, similar map[uint64]Pair) bool {
	for i, a := range members {
		pa := t.Dirs[a].Parent
		for _, b := range members[i+1:] {
			pb := t.Dirs[b].Parent
			if pa < 0 || pb < 0 || pa == pb {
				return false
			}
			if _, ok := similar[pairKey(pa, pb)]; !ok {
				return false
			}
		}
	}
	return true
}

func (t *Tree) duplicates(opt Options) []Group {
	exact := t.groupBy(func(d *Dir) any { return d.Exact }, opt)
	content := t.groupBy(func(d *Dir) any { return d.Content }, opt)

	var out []Group
	out = append(out, t.maximal(exact, Identical)...)
	for _, g := range t.maximal(content, SameContent) {
		// Skip groups that are entirely one identical group.
		same := true
		for _, d := range g.Dirs[1:] {
			if t.Dirs[d].Exact != t.Dirs[g.Dirs[0]].Exact {
				same = false
				break
			}
		}
		if !same {
			out = append(out, g)
		}
	}
	sort.SliceStable(out, func(a, b int) bool {
		ra, rb := out[a].Reclaimable(), out[b].Reclaimable()
		if ra != rb {
			return ra > rb
		}
		return out[a].Kind < out[b].Kind
	})
	return out
}

// groupBy groups folders with equal keys. Within a group, a folder that
// merely wraps another member (A containing only A/B) is dropped, since that
// is no copy.
func (t *Tree) groupBy(key func(*Dir) any, opt Options) map[int][]int {
	byKey := map[any][]int{}
	for _, d := range t.Dirs {
		if d.Count == 0 || d.Bytes < opt.MinBytes || d.Bytes == 0 {
			continue
		}
		k := key(d)
		byKey[k] = append(byKey[k], d.ID)
	}
	groupOf := map[int][]int{} // folder -> its group (shared slice)
	for _, members := range byKey {
		if len(members) < 2 {
			continue
		}
		in := make(map[int]bool, len(members))
		for _, m := range members {
			in[m] = true
		}
		wrapper := map[int]bool{}
		for _, m := range members {
			for p := t.Dirs[m].Parent; p >= 0; p = t.Dirs[p].Parent {
				if in[p] {
					wrapper[p] = true
				}
			}
		}
		var kept []int
		for _, m := range members {
			if !wrapper[m] {
				kept = append(kept, m)
			}
		}
		if len(kept) < 2 {
			continue
		}
		sort.Ints(kept)
		for _, d := range kept {
			groupOf[d] = kept
		}
	}
	return groupOf
}

// maximal drops groups that are implied by a group of their parents: when
// every member's parent is a distinct member of one and the same group.
func (t *Tree) maximal(groupOf map[int][]int, kind Kind) []Group {
	seen := map[int]bool{}
	var out []Group
	for d, members := range groupOf {
		if seen[members[0]] || d != members[0] {
			continue
		}
		seen[members[0]] = true
		if t.impliedByParents(members, groupOf) {
			continue
		}
		first := t.Dirs[members[0]]
		out = append(out, Group{Kind: kind, Dirs: members, Count: first.Count, Bytes: first.Bytes})
	}
	return out
}

func (t *Tree) impliedByParents(members []int, groupOf map[int][]int) bool {
	var parentGroup []int
	parents := map[int]bool{}
	for _, m := range members {
		p := t.Dirs[m].Parent
		if p < 0 || parents[p] {
			return false
		}
		parents[p] = true
		g, ok := groupOf[p]
		if !ok {
			return false
		}
		if parentGroup == nil {
			parentGroup = g
		} else if g[0] != parentGroup[0] {
			return false
		}
	}
	return true
}
