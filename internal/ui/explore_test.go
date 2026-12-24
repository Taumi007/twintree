package ui

import (
	"context"
	"os"
	"path/filepath"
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
	if err := a.runXTrash(context.Background(), &job{}, dest); err != nil {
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
	if err := a.runXTrash(context.Background(), &job{}, root); err == nil {
		t.Fatal("root may not be trashed")
	}
}
