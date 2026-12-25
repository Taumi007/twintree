package ui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/taumi007/twintree/internal/analyze"
	"github.com/taumi007/twintree/internal/index"
	"github.com/taumi007/twintree/internal/scan"
)

// The browser ("Durchsuchen") shows the scanned folders like a file manager
// and, for the folder clicked, where else its content lies. Folders are
// addressed by their display path, which survives a new analysis.

// snapshot returns the tree and its explorer. The tree is never changed in
// place (a new one replaces it), so the caller may use both without the lock.
func (a *App) snapshot() (*analyze.Tree, *analyze.Explorer, map[string]int, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.tree == nil {
		return nil, nil, nil, errors.New("noch kein Scan vorhanden")
	}
	if a.ex == nil {
		a.ex = analyze.NewExplorer(a.tree)
	}
	return a.tree, a.ex, a.byPath, nil
}

type xEntry struct {
	Name        string `json:"name"`
	Path        string `json:"path"`
	Count       int    `json:"count"`
	Bytes       int64  `json:"bytes"`
	Unique      int32  `json:"unique"`
	UniqueBytes int64  `json:"unique_bytes"`
}

func entry(t *analyze.Tree, ex *analyze.Explorer, d int) xEntry {
	dd := t.Dirs[d]
	name := dd.Name
	if dd.Parent < 0 {
		name = t.Display(d)
	}
	return xEntry{Name: name, Path: t.Display(d), Count: dd.Count, Bytes: dd.Bytes,
		Unique: ex.Unique[d], UniqueBytes: ex.UniqueBytes[d]}
}

type xFile struct {
	I      int    `json:"i"`
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	Copies int    `json:"copies"`
}

func baseName(p string) string {
	if i := strings.LastIndexByte(p, '/'); i >= 0 {
		return p[i+1:]
	}
	return p
}

func lookup(byPath map[string]int, p string) (int, error) {
	d, ok := byPath[p]
	if !ok {
		return 0, errors.New("Ordner nicht im Index: " + p + " (verschoben oder neu? Dann neu scannen)")
	}
	return d, nil
}

// xDir lists a folder: its subfolders and files ("" lists the roots).
func (a *App) xDir(p string) (any, error) {
	t, ex, byPath, err := a.snapshot()
	if err != nil {
		return nil, err
	}
	out := map[string]any{"path": p}
	var dirs []int
	files := []xFile{}
	crumbs := []xEntry{}
	if p == "" {
		for _, d := range t.Dirs {
			if d.Parent < 0 {
				dirs = append(dirs, d.ID)
			}
		}
	} else {
		d, err := lookup(byPath, p)
		if err != nil {
			return nil, err
		}
		for c := d; c >= 0; c = t.Dirs[c].Parent {
			crumbs = append([]xEntry{entry(t, ex, c)}, crumbs...)
		}
		out["self"] = entry(t, ex, d)
		dirs = t.Dirs[d].Children
		for _, fi := range t.Dirs[d].Files {
			f := &t.Idx.Files[fi]
			files = append(files, xFile{I: fi, Name: baseName(f.Path), Size: f.Size, Copies: ex.CopyCount(fi)})
		}
		sort.Slice(files, func(i, j int) bool { return analyze.NormName(files[i].Name) < analyze.NormName(files[j].Name) })
	}
	list := make([]xEntry, 0, len(dirs))
	for _, d := range dirs {
		if t.Dirs[d].Count > 0 || p != "" {
			list = append(list, entry(t, ex, d))
		}
	}
	sort.Slice(list, func(i, j int) bool { return analyze.NormName(list[i].Name) < analyze.NormName(list[j].Name) })
	out["crumbs"] = crumbs
	out["dirs"] = list
	if len(files) > 2000 {
		out["more_files"] = len(files) - 2000
		files = files[:2000]
	}
	out["files"] = files
	return out, nil
}

type xRel struct {
	xEntry
	Kind        string `json:"kind,omitempty"`
	Shared      int    `json:"shared,omitempty"`
	SharedBytes int64  `json:"shared_bytes,omitempty"`
}

// xInfo answers "where else is this folder's content?".
func (a *App) xInfo(p string) (any, error) {
	t, ex, byPath, err := a.snapshot()
	if err != nil {
		return nil, err
	}
	d, err := lookup(byPath, p)
	if err != nil {
		return nil, err
	}
	skip := map[int]bool{}
	same := []xRel{}
	for _, s := range ex.Same(d) {
		kind := "identisch"
		if s.Kind == analyze.SameFiles {
			kind = "gleicher Inhalt"
		}
		same = append(same, xRel{xEntry: entry(t, ex, s.Dir), Kind: kind})
		skip[s.Dir] = true
	}
	ov, n := ex.Overlaps(d)
	rel := func(list []analyze.Overlap) []xRel {
		out := []xRel{}
		for _, o := range list {
			out = append(out, xRel{xEntry: entry(t, ex, o.Dir), Shared: o.Shared, SharedBytes: o.SharedBytes})
			skip[o.Dir] = true
		}
		return out
	}
	contained := rel(ex.ContainedIn(ov, n, skip))
	similar := rel(ex.Similar(ov, n, skip, 12))

	names := []xRel{}
	for _, c := range ex.SameName(d) {
		if len(names) == 40 {
			break
		}
		kind := ""
		if t.Dirs[c].Content == t.Dirs[d].Content && t.Dirs[d].Count > 0 {
			kind = "gleicher Inhalt"
		}
		names = append(names, xRel{xEntry: entry(t, ex, c), Kind: kind})
	}
	sort.SliceStable(names, func(i, j int) bool { return names[i].Bytes > names[j].Bytes })

	only, onlyRel := ex.OnlyHere(d, 300)
	of := []map[string]any{}
	for i, f := range only {
		of = append(of, map[string]any{"rel": onlyRel[i], "size": t.Idx.Files[f].Size})
	}
	var prot analyze.Protection
	a.mu.Lock()
	if a.tree == t {
		prot = a.protection()
	}
	a.mu.Unlock()
	return map[string]any{
		"self": entry(t, ex, d), "considered": n,
		"protected": prot.In(d), "holds_protected": prot.Touches(d) && !prot.In(d),
		"same": same, "contained_in": contained, "similar": similar, "same_name": names,
		"only_here": of,
	}, nil
}

// xFileInfo lists where else a file's content lies.
func (a *App) xFileInfo(i int, dir string) (any, error) {
	t, ex, byPath, err := a.snapshot()
	if err != nil {
		return nil, err
	}
	if i < 0 || i >= len(t.Idx.Files) || t.Display(t.FileDir[i]) != dir {
		return nil, errors.New("Datei nicht mehr im Index, bitte Ansicht neu laden")
	}
	_ = byPath
	places := []map[string]any{}
	for _, o := range ex.Copies(i) {
		f := &t.Idx.Files[o]
		places = append(places, map[string]any{
			"dir": t.Display(t.FileDir[o]), "name": baseName(f.Path),
		})
	}
	sort.Slice(places, func(x, y int) bool { return places[x]["dir"].(string) < places[y]["dir"].(string) })
	f := &t.Idx.Files[i]
	return map[string]any{"name": baseName(f.Path), "size": f.Size, "dir": dir, "places": places,
		"empty": f.Size == 0}, nil
}

func (a *App) xSearch(q string) (any, error) {
	t, ex, _, err := a.snapshot()
	if err != nil {
		return nil, err
	}
	out := []xEntry{}
	for _, d := range ex.Search(q, 200) {
		out = append(out, entry(t, ex, d))
	}
	return out, nil
}

// movable checks that folder d may be moved from this computer. Caller
// holds a.mu.
func (a *App) movable(d int) error {
	dd := a.tree.Dirs[d]
	if dd.Parent < 0 {
		return errors.New("ein durchsuchter Hauptordner wird nicht verschoben")
	}
	if a.unmapped(dd.Root) {
		return errors.New("für diese NAS-Freigabe ist noch kein Netzwerkpfad eingetragen (unter „Start“)")
	}
	return nil
}

// runTrash moves folders chosen in the browser or the clean-up list to the
// trash. With safe set, the folders together must leave a copy of every
// file content (the clean-up list promises that).
func (a *App) runTrash(ctx context.Context, j *job, paths []string, safe bool) error {
	a.mu.Lock()
	if a.tree == nil {
		a.mu.Unlock()
		return errors.New("noch kein Scan vorhanden")
	}
	if a.ex == nil {
		a.ex = analyze.NewExplorer(a.tree)
	}
	prot := a.protection()
	type todo struct {
		path, root, rel string
		count           int
		bytes           int64
	}
	var list []todo
	var dirs []int
	for _, p := range paths {
		d, err := lookup(a.byPath, p)
		if err == nil {
			err = a.movable(d)
		}
		if err == nil && prot.Touches(d) {
			err = errors.New(p + " liegt im geschützten Hauptbestand oder enthält ihn")
		}
		if err != nil {
			a.mu.Unlock()
			return err
		}
		dd := a.tree.Dirs[d]
		dirs = append(dirs, d)
		list = append(list, todo{p, a.tree.Idx.Roots[dd.Root], dd.Path, dd.Count, dd.Bytes})
	}
	if safe {
		if err := a.ex.CheckRemoval(dirs, prot); err != nil {
			a.mu.Unlock()
			return err
		}
	}
	excludes := a.idx.Excludes
	a.mu.Unlock()
	if len(list) == 0 {
		return errors.New("nichts ausgewählt")
	}
	// Outer folders first, so a folder inside another one is skipped.
	sort.Slice(list, func(x, y int) bool { return len(list[x].rel) < len(list[y].rel) })

	batch := time.Now().Format("2006-01-02_150405")
	var done []string
	var moved int64
	var errs []string
	for n, it := range list {
		if ctx.Err() != nil {
			break
		}
		inside := false
		for _, o := range done {
			if strings.HasPrefix(it.path, o+string(filepath.Separator)) || strings.HasPrefix(it.path, o+"/") {
				inside = true
			}
		}
		if inside {
			continue
		}
		a.setProgress(j, fmt.Sprintf("%d/%d: prüfe %s", n+1, len(list), it.path))
		entries, err := scan.Walk(ctx, it.path, excludes)
		if err != nil {
			errs = append(errs, it.path+": nicht lesbar")
			continue
		}
		var b int64
		for _, e := range entries {
			b += e.Size
		}
		if len(entries) != it.count || b != it.bytes {
			errs = append(errs, it.path+" hat sich seit dem Scan verändert")
			continue
		}
		a.setProgress(j, fmt.Sprintf("%d/%d: verschiebe %s", n+1, len(list), it.path))
		e, err := moveToTrash(it.root, it.rel, batch)
		if err != nil {
			errs = append(errs, it.path+": "+err.Error())
			continue
		}
		e.Bytes, e.Count = it.bytes, it.count
		a.mu.Lock()
		e.Files = a.removeFromIndex(e.Root, relOf(e))
		a.trash = append(a.trash, e)
		_ = writeJSON(a.path("papierkorb.json"), a.trash)
		a.mu.Unlock()
		done = append(done, it.path)
		moved += it.bytes
	}
	a.setProgress(j, "aktualisiere die Übersicht …")
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(done) > 0 {
		_ = index.Save(a.path("index.json.gz"), a.idx)
		a.analyze()
	}
	if len(done) == 1 && len(list) == 1 {
		a.lastMsg = done[0] + " liegt jetzt im Papierkorb (" + scan.FormatBytes(moved) + ")."
	} else {
		a.lastMsg = fmt.Sprintf("%d Ordner in den Papierkorb verschoben (%s).", len(done), scan.FormatBytes(moved))
	}
	if len(errs) > 0 {
		return errors.New("nicht verschoben: " + strings.Join(errs, "; ") + " – bitte neu scannen")
	}
	return ctx.Err()
}

// herkunft is the note written next to folders moved in the browser.
const herkunft = "twintree-herkunft.txt"

// runXMove moves a folder to dest (a new path on the same share) and
// updates the index, so no new scan is needed.
func (a *App) runXMove(ctx context.Context, j *job, p, dest string) error {
	a.mu.Lock()
	if a.tree == nil {
		a.mu.Unlock()
		return errors.New("noch kein Scan vorhanden")
	}
	d, err := lookup(a.byPath, p)
	if err == nil {
		err = a.movable(d)
	}
	if err != nil {
		a.mu.Unlock()
		return err
	}
	dd := a.tree.Dirs[d]
	r := dd.Root
	root, rel := a.tree.Idx.Roots[r], dd.Path
	a.mu.Unlock()

	dest = strings.TrimSpace(dest)
	destRel, ok := analyze.SplitDisplay(root, strings.TrimRight(dest, `/\`))
	if !ok || destRel == "" {
		return errors.New("das Ziel muss im selben durchsuchten Ordner liegen (" + root + "), sonst würde kopiert statt verschoben")
	}
	for _, part := range strings.Split(destRel, "/") {
		if part == "" || part == "." || part == ".." {
			return errors.New("ungültiger Zielpfad")
		}
	}
	if destRel == rel || strings.HasPrefix(destRel, rel+"/") {
		return errors.New("ein Ordner kann nicht in sich selbst verschoben werden")
	}
	if strings.HasPrefix(destRel+"/", scan.TrashDir+"/") {
		return errors.New("in den Papierkorb bitte mit „In den Papierkorb“")
	}
	src := filepath.Join(root, filepath.FromSlash(rel))
	dst := filepath.Join(root, filepath.FromSlash(destRel))
	if _, err := os.Lstat(dst); err == nil {
		return errors.New("am Ziel gibt es schon " + dest)
	}
	a.setProgress(j, "verschiebe "+p)
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	if err := os.Rename(src, dst); err != nil {
		return fmt.Errorf("verschieben fehlgeschlagen: %w", err)
	}
	removeEmptyUp(filepath.Dir(src), filepath.Clean(root))
	note := filepath.Join(filepath.Dir(dst), herkunft)
	if fh, err := os.OpenFile(note, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
		fmt.Fprintf(fh, "%s  %s  <-  %s\r\n", time.Now().Format("2006-01-02 15:04"), filepath.Base(dst), p)
		fh.Close()
	}

	a.setProgress(j, "aktualisiere die Übersicht …")
	a.mu.Lock()
	defer a.mu.Unlock()
	next := *a.idx
	next.Files = append([]index.File(nil), a.idx.Files...)
	for i := range next.Files {
		f := &next.Files[i]
		if f.Root == r && strings.HasPrefix(f.Path, rel+"/") {
			f.Path = destRel + f.Path[len(rel):]
		}
	}
	a.idx = &next
	_ = index.Save(a.path("index.json.gz"), a.idx)
	a.analyze()
	a.lastMsg = p + " → " + dest
	return ctx.Err()
}
