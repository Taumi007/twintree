package analyze_test

import (
	"reflect"
	"sort"
	"testing"

	"github.com/taumi007/twintree/internal/analyze"
	"github.com/taumi007/twintree/internal/index"
)

func exploreFixture() (*analyze.Tree, *analyze.Explorer, func(string) int) {
	f := func(p, h string, size int64) index.File { return index.File{Path: p, Size: size, Full: h} }
	idx := &index.Index{Roots: []string{"/nas"}, Files: []index.File{
		// Sammlung/v1 and Sammlung/v2: v2 = v1 plus one file
		f("Sammlung/v1/a.jpg", "A", 10), f("Sammlung/v1/b.jpg", "B", 20),
		f("Sammlung/v2/a.jpg", "A", 10), f("Sammlung/v2/b.jpg", "B", 20), f("Sammlung/v2/c.jpg", "C", 30),
		// Alt/Urlaub: same files as v1, renamed
		f("Alt/Urlaub/x.jpg", "A", 10), f("Alt/Urlaub/y.jpg", "B", 20),
		// Nur/d.jpg exists once; Nur/e.jpg twice inside Nur
		f("Nur/d.jpg", "D", 40), f("Nur/sub/e.jpg", "E", 50), f("Nur/e2.jpg", "E", 50),
		f("Nur/leer.txt", "", 0),
	}}
	tr := analyze.Build(idx)
	ex := analyze.NewExplorer(tr)
	byPath := map[string]int{}
	for _, d := range tr.Dirs {
		byPath[d.Path] = d.ID
	}
	return tr, ex, func(p string) int { return byPath[p] }
}

func TestExplorerUnique(t *testing.T) {
	_, ex, id := exploreFixture()
	for p, want := range map[string]int32{
		"Sammlung/v1": 0, "Sammlung/v2": 1, "Sammlung": 1, "Alt": 0,
		"Nur": 3, "Nur/sub": 0, "": 11 - 1, // all but the empty file
	} {
		if got := ex.Unique[id(p)]; got != want {
			t.Errorf("Unique[%q] = %d, want %d", p, got, want)
		}
	}
	if b := ex.UniqueBytes[id("Sammlung/v2")]; b != 30 {
		t.Errorf("UniqueBytes v2 = %d", b)
	}
}

func TestExplorerRelations(t *testing.T) {
	tr, ex, id := exploreFixture()
	same := ex.Same(id("Sammlung/v1"))
	if len(same) != 1 || tr.Dirs[same[0].Dir].Path != "Alt/Urlaub" || same[0].Kind != analyze.SameFiles {
		t.Fatalf("Same = %+v", same)
	}
	list, n := ex.Overlaps(id("Sammlung/v1"))
	if n != 2 {
		t.Fatalf("considered = %d", n)
	}
	in := ex.ContainedIn(list, n, map[int]bool{id("Alt/Urlaub"): true})
	var got []string
	for _, o := range in {
		got = append(got, tr.Dirs[o.Dir].Path)
	}
	sort.Strings(got)
	if !reflect.DeepEqual(got, []string{"Sammlung/v2"}) {
		t.Fatalf("ContainedIn = %v", got)
	}
	files, rel := ex.OnlyHere(id("Sammlung/v2"), 10)
	if len(files) != 1 || rel[0] != "c.jpg" {
		t.Fatalf("OnlyHere = %v", rel)
	}
	_, rel = ex.OnlyHere(id("Nur"), 10)
	sort.Strings(rel)
	if !reflect.DeepEqual(rel, []string{"d.jpg", "e2.jpg", "sub/e.jpg"}) {
		t.Fatalf("OnlyHere Nur = %v", rel)
	}
	if s := ex.Search("URLAUB", 10); len(s) != 1 {
		t.Fatalf("Search = %v", s)
	}
	if c := ex.CopyCount(0); c != 2 {
		t.Fatalf("CopyCount = %d", c)
	}
}
