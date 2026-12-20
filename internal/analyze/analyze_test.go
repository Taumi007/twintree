package analyze_test

import (
	"context"
	"math/rand"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/taumi007/twintree/internal/analyze"
	"github.com/taumi007/twintree/internal/index"
	"github.com/taumi007/twintree/internal/scan"
)

func content(seed int64, size int) []byte {
	b := make([]byte, size)
	rand.New(rand.NewSource(seed)).Read(b)
	return b
}

func write(t *testing.T, root, rel string, data []byte) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

// fixture builds a small NAS-like tree:
//
//	Fotos/            original
//	Backup/Fotos/     exact copy (with a .DS_Store and NFD umlauts)
//	Sortiert/         same files, renamed and rearranged
//	Projekt_v1/       older version of Projekt_v2
//	Projekt_v2/
//	Video/a.bin, Video/b.bin  same size and same ends, different middle
func fixture(t *testing.T) string {
	root := t.TempDir()
	a := content(1, 200_000)
	b := content(2, 300_000)
	note := []byte("Notizen")
	for _, base := range []string{"Fotos", "Backup/Fotos"} {
		write(t, root, base+"/2020/a.jpg", a)
		write(t, root, base+"/2020/b.jpg", b)
		name := "Übersicht.txt" // NFC
		if strings.HasPrefix(base, "Backup") {
			name = "U\u0308bersicht.txt" // NFD, as macOS writes it
		}
		write(t, root, base+"/"+name, note)
	}
	write(t, root, "Backup/Fotos/.DS_Store", []byte("finder"))
	write(t, root, "Sortiert/Urlaub/bild1.jpg", a)
	write(t, root, "Sortiert/bild2.jpg", b)
	write(t, root, "Sortiert/liste.txt", note)

	doc1 := content(3, 400_000)
	doc2 := content(4, 250_000)
	for _, v := range []string{"Projekt_v1", "Projekt_v2"} {
		write(t, root, v+"/plan.pdf", doc1)
		write(t, root, v+"/daten/tabelle.xlsx", doc2)
	}
	write(t, root, "Projekt_v1/notiz.txt", []byte("Stand 1"))
	write(t, root, "Projekt_v2/notiz.txt", []byte("Stand 2, mit mehr Text"))
	write(t, root, "Projekt_v2/neu.txt", content(5, 1000))

	x := content(6, 500_000)
	y := append([]byte(nil), x...)
	y[250_000] ^= 0xff
	write(t, root, "Video/a.bin", x)
	write(t, root, "Video/b.bin", y)
	return root
}

func runScan(t *testing.T, root string, prev *index.Index) *index.Index {
	t.Helper()
	idx, err := scan.Run(context.Background(), scan.Options{
		Roots:       []string{root},
		Excludes:    scan.DefaultExcludes,
		WalkWorkers: 4,
		HashWorkers: 2,
		Previous:    prev,
	})
	if err != nil {
		t.Fatal(err)
	}
	return idx
}

func paths(tr *analyze.Tree, dirs []int) []string {
	var out []string
	for _, d := range dirs {
		out = append(out, tr.Dirs[d].Path)
	}
	sort.Strings(out)
	return out
}

func TestDuplicatesAndSimilar(t *testing.T) {
	root := fixture(t)
	idx := runScan(t, root, nil)
	for _, f := range idx.Files {
		if strings.HasSuffix(f.Path, ".DS_Store") {
			t.Fatalf("excluded file indexed: %s", f.Path)
		}
	}
	tr := analyze.Build(idx)
	opt := analyze.Options{MinSimilar: 0.5}
	groups, pairs := tr.Analyze(opt)

	var ident, same [][]string
	for _, g := range groups {
		if g.Kind == analyze.Identical {
			ident = append(ident, paths(tr, g.Dirs))
		} else {
			same = append(same, paths(tr, g.Dirs))
		}
	}
	// Only the topmost copy is reported, not 2020/ below it.
	if len(ident) != 1 || strings.Join(ident[0], "|") != "Backup/Fotos|Fotos" {
		t.Fatalf("identical groups = %v", ident)
	}
	if len(same) != 1 || strings.Join(same[0], "|") != "Backup/Fotos|Fotos|Sortiert" {
		t.Fatalf("same-content groups = %v", same)
	}

	if len(pairs) != 1 {
		var got []string
		for _, p := range pairs {
			got = append(got, tr.Dirs[p.A].Path+" ~ "+tr.Dirs[p.B].Path)
		}
		t.Fatalf("similar pairs = %v", got)
	}
	p := pairs[0]
	if got := paths(tr, []int{p.A, p.B}); strings.Join(got, "|") != "Projekt_v1|Projekt_v2" {
		t.Fatalf("pair = %v", got)
	}
	d := tr.Compare(p.A, p.B)
	if tr.Dirs[p.A].Path == "Projekt_v2" {
		d = tr.Compare(p.B, p.A)
	}
	if len(d.Same) != 2 || strings.Join(d.Changed, ",") != "notiz.txt" ||
		len(d.OnlyA) != 0 || strings.Join(d.OnlyB, ",") != "neu.txt" {
		t.Fatalf("diff = %+v", d)
	}
}

func TestPartialHashDoesNotMatchDifferentMiddle(t *testing.T) {
	root := fixture(t)
	idx := runScan(t, root, nil)
	ids := map[string]string{}
	for _, f := range idx.Files {
		ids[f.Path] = f.ID()
	}
	if ids["Video/a.bin"] == ids["Video/b.bin"] {
		t.Fatal("files with different middle got the same identity")
	}
	if ids["Fotos/2020/a.jpg"] != ids["Sortiert/Urlaub/bild1.jpg"] {
		t.Fatal("equal files got different identities")
	}
}

func TestOnlyCandidatesAreRead(t *testing.T) {
	root := fixture(t)
	idx := runScan(t, root, nil)
	for _, f := range idx.Files {
		if f.Path == "Projekt_v2/neu.txt" && (f.Full != "" || f.Partial != "") {
			t.Fatal("file with a unique size was read")
		}
	}
	again := runScan(t, root, idx)
	if again.HashedBytes != 0 {
		t.Fatalf("second scan read %d bytes, want 0 (cache)", again.HashedBytes)
	}
	tr := analyze.Build(again)
	if n := len(tr.Duplicates(analyze.Options{MinSimilar: 0.5})); n != 2 {
		t.Fatalf("groups after cached scan = %d, want 2", n)
	}
}

func TestIndexRoundTrip(t *testing.T) {
	root := fixture(t)
	idx := runScan(t, root, nil)
	p := filepath.Join(t.TempDir(), "i.json.gz")
	if err := index.Save(p, idx); err != nil {
		t.Fatal(err)
	}
	back, err := index.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(back.Files) != len(idx.Files) || back.Files[0] != idx.Files[0] {
		t.Fatal("index changed on save/load")
	}
}
