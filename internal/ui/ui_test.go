package ui

import (
	"context"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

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

func blob(seed int64, n int) []byte {
	b := make([]byte, n)
	rand.New(rand.NewSource(seed)).Read(b)
	return b
}

// setup: Fotos == Backup/Fotos == Backup/Fotos_Kopie; Projekt_v1 is an
// older version of Projekt_v2 (v2 contains everything of v1 plus one file).
func setup(t *testing.T) (*App, string) {
	t.Helper()
	root := t.TempDir()
	for _, base := range []string{"Fotos", "Backup/Fotos", "Backup/Fotos_Kopie"} {
		write(t, root, base+"/a.jpg", blob(1, 300_000))
		write(t, root, base+"/sub/b.jpg", blob(2, 200_000))
	}
	for _, v := range []string{"Projekt_v1", "Projekt_v2"} {
		write(t, root, v+"/plan.pdf", blob(3, 400_000))
		write(t, root, v+"/daten.xlsx", blob(4, 300_000))
	}
	write(t, root, "Projekt_v2/neu.txt", blob(5, 50_000))

	a, err := New(t.TempDir(), "test")
	if err != nil {
		t.Fatal(err)
	}
	a.settings.Roots = []string{root}
	a.settings.MinSize = "0"
	a.settings.VerifyContent = true
	if err := a.runScan(context.Background(), &job{}); err != nil {
		t.Fatal(err)
	}
	return a, root
}

func (a *App) groupFor(t *testing.T, member string) string {
	t.Helper()
	for _, g := range a.groups {
		k := a.groupKey(g)
		if strings.Contains(k, member) {
			return k
		}
	}
	t.Fatalf("no group with %s", member)
	return ""
}

func TestApplyAndRestore(t *testing.T) {
	a, root := setup(t)
	fotos := filepath.Join(root, "Fotos")
	key := a.groupFor(t, fotos)
	if err := a.decide("group", key, fotos); err != nil {
		t.Fatal(err)
	}
	if len(a.pairs) != 1 {
		t.Fatalf("pairs = %d, want 1", len(a.pairs))
	}
	p := a.pairs[0]
	dec := RemoveA
	if a.tree.Dirs[p.A].Path == "Projekt_v2" {
		dec = RemoveB
	}
	if err := a.decide("pair", a.pinfo[0].key, dec); err != nil {
		t.Fatal(err)
	}

	plan := a.plan()
	var ok []string
	for _, it := range plan {
		if it.Conflict == "" {
			ok = append(ok, a.tree.Dirs[it.dir].Path)
			if it.Warning != "" {
				t.Errorf("unexpected warning for %s: %s", it.Path, it.Warning)
			}
		}
	}
	if strings.Join(ok, ",") == "" || len(ok) != 3 {
		t.Fatalf("plan = %v", ok)
	}

	var results []ApplyResult
	if err := a.runApply(context.Background(), &job{}, &results); err != nil {
		t.Fatal(err)
	}
	for _, r := range results {
		if !r.OK {
			t.Fatalf("apply %s: %s", r.Path, r.Error)
		}
	}
	for _, gone := range []string{"Backup", "Projekt_v1"} { // Backup was left empty
		if _, err := os.Stat(filepath.Join(root, gone)); !os.IsNotExist(err) {
			t.Errorf("%s still there", gone)
		}
	}
	for _, kept := range []string{"Fotos/a.jpg", "Projekt_v2/neu.txt"} {
		if _, err := os.Stat(filepath.Join(root, kept)); err != nil {
			t.Errorf("%s missing: %v", kept, err)
		}
	}
	if len(a.trash) != 3 || len(a.groups) != 0 || len(a.pairs) != 0 {
		t.Fatalf("after apply: trash=%d groups=%d pairs=%d", len(a.trash), len(a.groups), len(a.pairs))
	}
	if _, err := os.Stat(filepath.Join(a.trash[0].Trash, "a.jpg")); err != nil && !strings.Contains(a.trash[0].Trash, "Projekt") {
		t.Errorf("trash content missing: %v", err)
	}

	// Restore everything: the folders and the analysis come back.
	ids := []string{}
	for _, e := range a.trash {
		ids = append(ids, e.ID)
	}
	for _, id := range ids {
		if err := a.restore(id); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "Backup/Fotos_Kopie/sub/b.jpg")); err != nil {
		t.Fatal("not restored")
	}
	if len(a.groups) != 1 || len(a.pairs) != 1 {
		t.Fatalf("after restore: groups=%d pairs=%d", len(a.groups), len(a.pairs))
	}
}

func TestPlanNeverMovesKeptFolder(t *testing.T) {
	a, root := setup(t)
	// Keep the copy inside Backup, then try to remove Backup's parent-level
	// copy as a version decision: the kept folder must survive.
	keep := filepath.Join(root, "Backup", "Fotos")
	if err := a.decide("group", a.groupFor(t, keep), keep); err != nil {
		t.Fatal(err)
	}
	for _, it := range a.plan() {
		if it.Conflict == "" && (it.Path == keep || strings.HasPrefix(keep, it.Path+string(filepath.Separator))) {
			t.Fatalf("plan moves kept folder via %s", it.Path)
		}
	}
	// A root is never moved.
	for _, it := range a.plan() {
		if it.Path == root && it.Conflict == "" {
			t.Fatal("plan moves a root")
		}
	}
}

func TestChangedFolderIsNotMoved(t *testing.T) {
	a, root := setup(t)
	fotos := filepath.Join(root, "Fotos")
	if err := a.decide("group", a.groupFor(t, fotos), fotos); err != nil {
		t.Fatal(err)
	}
	// Someone adds a file to a copy after the scan.
	write(t, root, "Backup/Fotos/neu.jpg", blob(9, 1000))
	var results []ApplyResult
	_ = a.runApply(context.Background(), &job{}, &results)
	for _, r := range results {
		if r.Path == filepath.Join(root, "Backup", "Fotos") && r.OK {
			t.Fatal("changed folder was moved")
		}
	}
	if _, err := os.Stat(filepath.Join(root, "Backup/Fotos/neu.jpg")); err != nil {
		t.Fatal("changed folder is gone")
	}
}

func TestPurgeOnlyInsideTrash(t *testing.T) {
	a, _ := setup(t)
	a.trash = []TrashEntry{{ID: "x", Trash: "/etc", TrashTop: "/"}}
	if err := a.purge("x"); err == nil {
		t.Fatal("purge outside the trash folder was allowed")
	}
}

func TestMigrateDecisionsToNetworkPath(t *testing.T) {
	a, _ := New(t.TempDir(), "test")
	nas := "/volume/x/.srv/.unifi-drive/Daten/.data"
	a.decisions.Groups[nas+"/Backup/Fotos\n"+nas+"/Fotos"] = nas + "/Fotos"
	a.decisions.Pairs[nas+"/Projekt_v1\n"+nas+"/Projekt_v2"] = RemoveA
	a.migrateDecisions([]string{nas}, []string{`\\unas\Daten`})
	want := `\\unas\Daten\Backup\Fotos` + "\n" + `\\unas\Daten\Fotos`
	if got := a.decisions.Groups[want]; got != `\\unas\Daten\Fotos` {
		t.Fatalf("groups = %v", a.decisions.Groups)
	}
	if a.decisions.Pairs[`\\unas\Daten\Projekt_v1`+"\n"+`\\unas\Daten\Projekt_v2`] != RemoveA {
		t.Fatalf("pairs = %v", a.decisions.Pairs)
	}
}
