package ui

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
)

func TestExploreInfoMoveAndTrash(t *testing.T) {
	a, root := setup(t)
	v1 := filepath.Join(root, "Projekt_v1")
	info, err := a.xInfo(v1)
	if err != nil {
		t.Fatal(err)
	}
	m := info.(map[string]any)
	in := m["contained_in"].([]xRel)
	if len(in) != 1 || in[0].Path != filepath.Join(root, "Projekt_v2") {
		t.Fatalf("contained_in = %+v", in)
	}
	if self := m["self"].(xEntry); self.Unique != 0 {
		t.Fatalf("v1 unique = %d, want 0", self.Unique)
	}

	// Move v1 into a collection folder: the index follows without a scan.
	dest := filepath.Join(root, "_Sammlung", "Projekt", "v1")
	if err := a.runXMove(context.Background(), &job{}, v1, dest); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dest, "plan.pdf")); err != nil {
		t.Fatal("not moved:", err)
	}
	note, _ := os.ReadFile(filepath.Join(root, "_Sammlung", "Projekt", herkunft))
	if !strings.Contains(string(note), v1) {
		t.Fatalf("note = %q", note)
	}
	if _, ok := a.byPath[dest]; !ok {
		t.Fatal("index does not know the new place")
	}
	if _, ok := a.byPath[v1]; ok {
		t.Fatal("index still knows the old place")
	}
	// Into itself, outside the root, onto an existing folder: refused.
	for _, bad := range []string{filepath.Join(dest, "x"), filepath.Join(t.TempDir(), "x"), filepath.Join(root, "Fotos")} {
		if err := a.runXMove(context.Background(), &job{}, dest, bad); err == nil {
			t.Fatalf("move to %s allowed", bad)
		}
	}

	// Trash the moved copy and restore it.
	if err := a.runTrash(context.Background(), &job{}, []string{dest}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dest); !os.IsNotExist(err) {
		t.Fatal("still there")
	}
	if len(a.trash) != 1 {
		t.Fatalf("trash = %d", len(a.trash))
	}
	if err := a.restore(a.trash[0].ID); err != nil {
		t.Fatal(err)
	}
	if _, ok := a.byPath[dest]; !ok {
		t.Fatal("restore did not re-add to index")
	}
	if err := a.runTrash(context.Background(), &job{}, []string{root}, false); err == nil {
		t.Fatal("root may not be trashed")
	}
}

func TestCleanListAndProtection(t *testing.T) {
	a, root := setup(t)
	fotos := filepath.Join(root, "Fotos")
	if _, err := a.protect(fotos, true); err != nil {
		t.Fatal(err)
	}
	res, err := a.clean()
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, it := range res.(map[string]any)["removable"].([]removalView) {
		paths = append(paths, it.Path)
		if it.KeptIn == "" {
			t.Errorf("%s: no kept copy", it.Path)
		}
	}
	sort.Strings(paths)
	// Backup (both photo copies) and Projekt_v1 (all in v2) can go; the
	// protected Fotos never.
	want := []string{filepath.Join(root, "Backup"), filepath.Join(root, "Projekt_v1")}
	if !reflect.DeepEqual(paths, want) {
		t.Fatalf("removable = %v, want %v", paths, want)
	}
	if err := a.runTrash(context.Background(), &job{}, []string{fotos}, true); err == nil {
		t.Fatal("protected folder trashed")
	}
	if err := a.runTrash(context.Background(), &job{}, paths, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(fotos, "a.jpg")); err != nil {
		t.Fatal("protected copy gone")
	}
	if len(a.trash) != 2 {
		t.Fatalf("trash = %d", len(a.trash))
	}
	// Now Fotos is the only copy: nothing more can go.
	res, _ = a.clean()
	if n := len(res.(map[string]any)["removable"].([]removalView)); n != 0 {
		t.Fatalf("still %d removable", n)
	}
}
