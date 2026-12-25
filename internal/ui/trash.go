package ui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/taumi007/twintree/internal/index"
	"github.com/taumi007/twintree/internal/scan"
)

// PlanItem is one folder the user's choices would move to the trash.
type PlanItem struct {
	Path     string `json:"path"`
	Keep     string `json:"keep"` // the copy or version that stays
	Bytes    int64  `json:"bytes"`
	Count    int    `json:"count"`
	Reason   string `json:"reason"`
	Warning  string `json:"warning,omitempty"`  // moves files that exist nowhere else
	Conflict string `json:"conflict,omitempty"` // will not be moved, see text
	dir      int
	keepDir  int
	subset   bool // content must be contained in keep (pairs) instead of equal
}

// TrashEntry records a moved folder so it can be restored.
type TrashEntry struct {
	ID       string       `json:"id"`
	Original string       `json:"original"`
	Trash    string       `json:"trash"`
	TrashTop string       `json:"trash_top"` // the _twintree_Papierkorb folder
	Root     string       `json:"root"`
	Keep     string       `json:"keep"`
	Bytes    int64        `json:"bytes"`
	Count    int          `json:"count"`
	Moved    time.Time    `json:"moved"`
	Files    []index.File `json:"files"` // index entries, re-added on restore
}

// plan turns the decisions into moves. Caller holds a.mu.
//
// Safety rules: a folder that is to be kept, or that contains one, is never
// moved; a root folder is never moved; nested moves collapse into the
// outer one.
func (a *App) plan() []PlanItem {
	if a.tree == nil {
		return nil
	}
	var items []PlanItem
	kept := map[int]bool{}
	for _, g := range a.groups {
		keep, ok := a.decisions.Groups[a.groupKey(g)]
		if !ok {
			continue
		}
		kd, ok := a.byPath[keep]
		if !ok {
			continue
		}
		kept[kd] = true
		reason := "identische Kopie"
		if g.Kind != 0 {
			reason = "gleicher Inhalt"
		}
		for _, d := range g.Dirs {
			if d != kd {
				items = append(items, a.item(d, kd, reason, false))
			}
		}
	}
	for i, p := range a.pairs {
		dec := a.decisions.Pairs[a.pinfo[i].key]
		var rm, kd int
		var lost int
		var lostBytes int64
		switch dec {
		case RemoveA:
			rm, kd = p.A, p.B
			lost, lostBytes = a.pinfo[i].OnlyA+a.pinfo[i].Changed, a.pinfo[i].BytesA
		case RemoveB:
			rm, kd = p.B, p.A
			lost, lostBytes = a.pinfo[i].OnlyB+a.pinfo[i].Changed, a.pinfo[i].BytesB
		default:
			continue
		}
		kept[kd] = true
		it := a.item(rm, kd, "älterer/anderer Versionsstand", true)
		if lost > 0 {
			it.Warning = fmt.Sprintf("%d Dateien (%s) gibt es nur in diesem Ordner. Sie landen mit im Papierkorb.",
				lost, scan.FormatBytes(lostBytes))
		}
		items = append(items, it)
	}

	// Same folder from two decisions: keep the first.
	seen := map[int]bool{}
	uniq := items[:0]
	for _, it := range items {
		if !seen[it.dir] {
			seen[it.dir] = true
			uniq = append(uniq, it)
		}
	}
	items = uniq

	// holdsKept[d] is a kept folder that d is or contains.
	holdsKept := map[int]int{}
	for k := range kept {
		for d := k; d >= 0; d = a.tree.Dirs[d].Parent {
			if _, ok := holdsKept[d]; !ok {
				holdsKept[d] = k
			}
		}
	}
	prot := a.protection()
	for i := range items {
		it := &items[i]
		if prot.Touches(it.dir) {
			it.Conflict = "Liegt im geschützten Hauptbestand oder enthält ihn."
		} else if a.tree.Dirs[it.dir].Parent < 0 {
			it.Conflict = "Ein durchsuchter Hauptordner wird nie verschoben."
		} else if a.unmapped(a.tree.Dirs[it.dir].Root) {
			it.Conflict = "Für diese NAS-Freigabe ist noch kein Netzwerkpfad eingetragen (unter „Start“), " +
				"über den twintree den Ordner verschieben kann."
		} else if k, ok := holdsKept[it.dir]; ok {
			it.Conflict = "Enthält " + a.tree.Display(k) + ", der behalten werden soll."
		}
	}
	// Folders inside another folder that is moved anyway.
	moving := map[int]int{}
	for i, it := range items {
		if it.Conflict == "" {
			moving[it.dir] = i
		}
	}
	for i := range items {
		if items[i].Conflict != "" {
			continue
		}
		for d := a.tree.Dirs[items[i].dir].Parent; d >= 0; d = a.tree.Dirs[d].Parent {
			if j, ok := moving[d]; ok {
				items[i].Conflict = "Liegt in " + items[j].Path + ", der ohnehin verschoben wird."
				break
			}
		}
	}
	sort.SliceStable(items, func(i, j int) bool {
		if (items[i].Conflict == "") != (items[j].Conflict == "") {
			return items[i].Conflict == ""
		}
		return items[i].Bytes > items[j].Bytes
	})
	return items
}

func (a *App) item(dir, keep int, reason string, subset bool) PlanItem {
	d := a.tree.Dirs[dir]
	return PlanItem{
		Path: a.tree.Display(dir), Keep: a.tree.Display(keep),
		Bytes: d.Bytes, Count: d.Count, Reason: reason,
		dir: dir, keepDir: keep, subset: subset,
	}
}

// ApplyResult is what happened to one plan item.
type ApplyResult struct {
	Path  string `json:"path"`
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

func (a *App) runApply(ctx context.Context, j *job, results *[]ApplyResult) error {
	a.mu.Lock()
	if a.idx == nil {
		a.mu.Unlock()
		return errors.New("noch kein Scan vorhanden")
	}
	var todo []PlanItem
	for _, it := range a.plan() {
		if it.Conflict == "" {
			todo = append(todo, it)
		}
	}
	verify := a.settings.VerifyContent
	excludes := a.idx.Excludes
	tree := a.tree
	a.mu.Unlock()
	if len(todo) == 0 {
		return errors.New("nichts zu verschieben – erst Kopien auswählen")
	}

	batch := time.Now().Format("2006-01-02_150405")
	var moved []TrashEntry
	for n, it := range todo {
		if ctx.Err() != nil {
			break
		}
		a.setProgress(j, fmt.Sprintf("%d/%d: prüfe %s", n+1, len(todo), it.Path))
		err := a.check(ctx, j, it, excludes, verify, n, len(todo))
		var entry TrashEntry
		if err == nil {
			a.setProgress(j, fmt.Sprintf("%d/%d: verschiebe %s", n+1, len(todo), it.Path))
			d := tree.Dirs[it.dir]
			entry, err = moveToTrash(tree.Idx.Roots[d.Root], d.Path, batch)
			entry.Keep, entry.Bytes, entry.Count = it.Keep, it.Bytes, it.Count
		}
		res := ApplyResult{Path: it.Path, OK: err == nil}
		if err != nil {
			res.Error = err.Error()
		}
		a.mu.Lock()
		if err == nil {
			// Record each move at once, so it can be restored even if the
			// program is stopped halfway.
			entry.Files = a.removeFromIndex(entry.Root, relOf(entry))
			a.trash = append(a.trash, entry)
			_ = writeJSON(a.path("papierkorb.json"), a.trash)
			moved = append(moved, entry)
		}
		*results = append(*results, res)
		a.mu.Unlock()
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	if len(moved) > 0 {
		_ = index.Save(a.path("index.json.gz"), a.idx)
		a.analyze()
	}
	var bytes int64
	for _, m := range moved {
		bytes += m.Bytes
	}
	a.lastMsg = fmt.Sprintf("%d von %d Ordnern in den Papierkorb verschoben (%s).", len(moved), len(todo), scan.FormatBytes(bytes))
	return ctx.Err()
}

// check makes sure the folders still look as scanned and, if asked, that
// the content really is in the copy that stays.
func (a *App) check(ctx context.Context, j *job, it PlanItem, excludes []string, verify bool, n, total int) error {
	a.mu.Lock()
	tree := a.tree
	a.mu.Unlock()
	rm, err := scan.Walk(ctx, it.Path, excludes)
	if err != nil {
		return fmt.Errorf("nicht lesbar: %w", err)
	}
	keep, err := scan.Walk(ctx, it.Keep, excludes)
	if err != nil {
		return fmt.Errorf("zu behaltende Kopie nicht lesbar: %w", err)
	}
	same := func(list []scan.Entry, dir int) bool {
		var b int64
		for _, e := range list {
			b += e.Size
		}
		return len(list) == tree.Dirs[dir].Count && b == tree.Dirs[dir].Bytes
	}
	if !same(rm, it.dir) || !same(keep, it.keepDir) {
		return errors.New("hat sich seit dem Scan verändert – bitte neu scannen")
	}
	if !verify || it.Warning != "" {
		return nil // a version whose own files the user accepted to move
	}
	var done atomic.Int64
	var total64 int64
	for _, e := range rm {
		total64 += e.Size
	}
	for _, e := range keep {
		total64 += e.Size
	}
	hashAll := func(list []scan.Entry) (map[string]int, error) {
		m := map[string]int{}
		for _, e := range list {
			a.setProgress(j, fmt.Sprintf("%d/%d: prüfe Inhalt, %s von %s", n+1, total,
				scan.FormatBytes(done.Load()), scan.FormatBytes(total64)))
			if e.Size == 0 {
				m["empty"]++
				continue
			}
			h, err := scan.HashFile(ctx, e.Abs, &done)
			if err != nil {
				return nil, err
			}
			m[h]++
		}
		return m, nil
	}
	hr, err := hashAll(rm)
	if err != nil {
		return fmt.Errorf("Inhaltsprüfung: %w", err)
	}
	hk, err := hashAll(keep)
	if err != nil {
		return fmt.Errorf("Inhaltsprüfung: %w", err)
	}
	if it.subset {
		for h := range hr {
			if hk[h] == 0 {
				return errors.New("enthält Dateien, die in der anderen Version fehlen")
			}
		}
		return nil
	}
	if len(hr) != len(hk) {
		return errors.New("Inhalt stimmt nicht mehr mit der Kopie überein")
	}
	for h, c := range hr {
		if hk[h] != c {
			return errors.New("Inhalt stimmt nicht mehr mit der Kopie überein")
		}
	}
	return nil
}

// moveToTrash renames root/rel to root/_twintree_Papierkorb/batch/rel. A
// rename on the same share is instant and never copies data; if it is not
// possible, nothing is moved.
func moveToTrash(root, rel, batch string) (TrashEntry, error) {
	top := filepath.Join(root, scan.TrashDir)
	src := filepath.Join(root, filepath.FromSlash(rel))
	dst := filepath.Join(top, batch, filepath.FromSlash(rel))
	if _, err := os.Lstat(dst); err == nil {
		return TrashEntry{}, errors.New("im Papierkorb liegt schon ein Ordner mit diesem Pfad")
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return TrashEntry{}, err
	}
	writeTrashNote(top)
	if err := os.Rename(src, dst); err != nil {
		removeEmptyUp(filepath.Dir(dst), top)
		return TrashEntry{}, fmt.Errorf("verschieben fehlgeschlagen: %w", err)
	}
	// Parent folders left empty by the move go too (restore recreates them).
	removeEmptyUp(filepath.Dir(src), filepath.Clean(root))
	return TrashEntry{
		ID: batch + "|" + src, Original: src, Trash: dst, TrashTop: top,
		Root: root, Moved: time.Now(),
	}, nil
}

func relOf(e TrashEntry) string {
	rel, _ := filepath.Rel(e.Root, e.Original)
	return filepath.ToSlash(rel)
}

func writeTrashNote(top string) {
	p := filepath.Join(top, "LIESMICH.txt")
	if _, err := os.Stat(p); err == nil {
		return
	}
	_ = os.WriteFile(p, []byte(strings.ReplaceAll(`Diese Ordner hat twintree hierher verschoben, statt sie zu löschen.

Jeder Unterordner hier ist ein Zeitpunkt (Datum_Uhrzeit). Darunter liegt der
Ordner mit demselben Pfad wie vorher, nur eben in diesem Papierkorb.

Wiederherstellen: in twintree unter "Papierkorb", oder den Ordner von Hand
zurückschieben. Endgültig löschen: in twintree, oder diesen Ordner löschen.
`, "\n", "\r\n")), 0o644)
}

// removeEmptyUp removes dir and its parents up to (excluding) stop while
// they are empty.
func removeEmptyUp(dir, stop string) {
	for dir != stop && strings.HasPrefix(dir, stop+string(filepath.Separator)) {
		if err := os.Remove(dir); err != nil {
			return
		}
		dir = filepath.Dir(dir)
	}
}

// removeFromIndex drops the files below root/rel and returns them.
func (a *App) removeFromIndex(root, rel string) []index.File {
	r := -1
	for i, x := range a.idx.Roots {
		if x == root {
			r = i
		}
	}
	if r < 0 {
		return nil
	}
	prefix := rel + "/"
	var removed []index.File
	kept := make([]index.File, 0, len(a.idx.Files))
	for _, f := range a.idx.Files {
		if f.Root == r && strings.HasPrefix(f.Path, prefix) {
			removed = append(removed, f)
		} else {
			kept = append(kept, f)
		}
	}
	// A new index value: the current tree still points at the old one and
	// stays consistent until analyze() replaces it.
	next := *a.idx
	next.Files = kept
	a.idx = &next
	return removed
}

// restore moves a trash entry back. Caller holds a.mu.
func (a *App) restore(id string) error {
	i := a.trashIndex(id)
	if i < 0 {
		return errors.New("Eintrag nicht gefunden")
	}
	e := a.trash[i]
	if _, err := os.Lstat(e.Original); err == nil {
		return errors.New("am ursprünglichen Ort liegt inzwischen wieder ein Ordner " + e.Original)
	}
	if err := os.MkdirAll(filepath.Dir(e.Original), 0o755); err != nil {
		return err
	}
	if err := os.Rename(e.Trash, e.Original); err != nil {
		return fmt.Errorf("zurückschieben fehlgeschlagen: %w", err)
	}
	removeEmptyUp(filepath.Dir(e.Trash), e.TrashTop)
	if a.idx != nil {
		for r, x := range a.idx.Roots {
			if x == e.Root {
				next := *a.idx
				next.Files = append(append([]index.File(nil), a.idx.Files...), e.Files...)
				for i := len(a.idx.Files); i < len(next.Files); i++ {
					next.Files[i].Root = r
				}
				a.idx = &next
			}
		}
		_ = index.Save(a.path("index.json.gz"), a.idx)
		a.analyze()
	}
	a.trash = append(a.trash[:i], a.trash[i+1:]...)
	return writeJSON(a.path("papierkorb.json"), a.trash)
}

// purge deletes a trash entry for good. Caller holds a.mu.
func (a *App) purge(id string) error {
	i := a.trashIndex(id)
	if i < 0 {
		return errors.New("Eintrag nicht gefunden")
	}
	e := a.trash[i]
	// Only ever delete inside a twintree trash folder.
	if filepath.Base(e.TrashTop) != scan.TrashDir || !strings.HasPrefix(e.Trash, e.TrashTop+string(filepath.Separator)) {
		return errors.New("unerwarteter Papierkorb-Pfad, nichts gelöscht")
	}
	if err := os.RemoveAll(e.Trash); err != nil {
		return fmt.Errorf("löschen fehlgeschlagen: %w", err)
	}
	removeEmptyUp(filepath.Dir(e.Trash), e.TrashTop)
	a.trash = append(a.trash[:i], a.trash[i+1:]...)
	return writeJSON(a.path("papierkorb.json"), a.trash)
}

func (a *App) trashIndex(id string) int {
	for i, e := range a.trash {
		if e.ID == id {
			return i
		}
	}
	return -1
}

func itoa(n int) string { return strconv.Itoa(n) }
