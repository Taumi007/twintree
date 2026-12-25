package analyze_test

import (
	"sort"
	"testing"

	"github.com/taumi007/twintree/internal/analyze"
	"github.com/taumi007/twintree/internal/index"
)

func cleanFixture() (*analyze.Tree, *analyze.Explorer, func(string) int) {
	f := func(p, h string, size int64) index.File { return index.File{Path: p, Size: size, Full: h} }
	idx := &index.Index{Roots: []string{"/nas"}, Files: []index.File{
		// three copies of the same backup
		f("A/Seagate/x", "X", 100), f("A/Seagate/y", "Y", 50),
		f("B/Kopie/Seagate/x", "X", 100), f("B/Kopie/Seagate/y", "Y", 50),
		f("C/Seagate alt/x", "X", 100), f("C/Seagate alt/y", "Y", 50),
		// a pair of mutual copies, and something unique
		f("D/p", "P", 30), f("E/p", "P", 30), f("E/only", "O", 10),
	}}
	tr := analyze.Build(idx)
	ex := analyze.NewExplorer(tr)
	byPath := map[string]int{}
	for _, d := range tr.Dirs {
		byPath[d.Path] = d.ID
	}
	return tr, ex, func(p string) int { return byPath[p] }
}

func removed(tr *analyze.Tree, rs []analyze.Removal) []string {
	var out []string
	for _, r := range rs {
		out = append(out, tr.Dirs[r.Dir].Path)
	}
	sort.Strings(out)
	return out
}

func TestRemovableKeepsOneCopy(t *testing.T) {
	tr, ex, id := cleanFixture()
	score := func(d int) int { return 0 }
	rs := ex.Removable(tr.Protect(nil), score)
	got := removed(tr, rs)
	// Two of the three Seagate copies and one of D/E's p can go, never all.
	if len(got) != 3 {
		t.Fatalf("removable = %v", got)
	}
	var dirs []int
	for _, r := range rs {
		dirs = append(dirs, r.Dir)
		if r.KeptIn < 0 {
			t.Fatalf("no kept copy for %s", tr.Dirs[r.Dir].Path)
		}
	}
	if err := ex.CheckRemoval(dirs, tr.Protect(nil)); err != nil {
		t.Fatal(err)
	}
	if err := ex.CheckRemoval([]int{id("A"), id("B"), id("C")}, tr.Protect(nil)); err == nil {
		t.Fatal("removing all copies allowed")
	}

	// Protect A: its copy stays, the other two go; A and its parents never.
	prot := tr.Protect([]int{id("A")})
	got = removed(tr, ex.Removable(prot, score))
	for _, p := range got {
		if p == "A" || p == "A/Seagate" {
			t.Fatalf("protected folder offered: %v", got)
		}
	}
	if err := ex.CheckRemoval([]int{id("A/Seagate")}, prot); err == nil {
		t.Fatal("protected folder removable")
	}

	dirs2, files, bytes := ex.MissingFrom(prot, 10)
	if files != 2 || bytes != 40 || len(dirs2) != 2 {
		t.Fatalf("missing = %+v %d %d", dirs2, files, bytes)
	}
	ty := ex.Types(5)
	if len(ty) != 1 || ty[0].Redundant != 2*150+30 {
		t.Fatalf("types = %+v", ty)
	}
}
