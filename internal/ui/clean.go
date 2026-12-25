package ui

import (
	"errors"
	"slices"
	"strings"

	"github.com/taumi007/twintree/internal/analyze"
)

// protection is the user's protected folders on the current tree. Caller
// holds a.mu.
func (a *App) protection() analyze.Protection {
	var dirs []int
	for _, p := range a.settings.Protect {
		if d, ok := a.byPath[p]; ok {
			dirs = append(dirs, d)
		}
	}
	return a.tree.Protect(dirs)
}

func (a *App) protect(p string, on bool) (any, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if on {
		if _, ok := a.byPath[p]; !ok {
			return nil, errors.New("Ordner nicht im Index: " + p)
		}
		if !slices.Contains(a.settings.Protect, p) {
			a.settings.Protect = append(a.settings.Protect, p)
		}
	} else {
		a.settings.Protect = slices.DeleteFunc(a.settings.Protect, func(x string) bool { return x == p })
	}
	a.cleanCache = nil
	return a.settings, writeJSON(a.path("einstellungen.json"), a.settings)
}

// removalView is a folder of the "can go" list and where a copy stays.
type removalView struct {
	xEntry
	KeptIn string `json:"kept_in"`
}

type cleanResult struct {
	tree *analyze.Tree
	key  string
	data map[string]any
}

// clean collects what helps to decide quickly what can go.
func (a *App) clean() (any, error) {
	t, ex, _, err := a.snapshot()
	if err != nil {
		return nil, err
	}
	a.mu.Lock()
	key := strings.Join(a.settings.Protect, "\n")
	if c := a.cleanCache; c != nil && c.tree == t && c.key == key {
		a.mu.Unlock()
		return c.data, nil
	}
	prot := a.protection()
	protected := []xEntry{}
	missingProt := []string{}
	for _, p := range a.settings.Protect {
		if d, ok := a.byPath[p]; ok {
			protected = append(protected, entry(t, ex, d))
		} else {
			missingProt = append(missingProt, p)
		}
	}
	a.mu.Unlock()

	score := func(d int) int { return copyWords(t.Dirs[d].Path)*100 + t.Dirs[d].Depth }
	rs := ex.Removable(prot, score)
	items := []removalView{}
	var total int64
	var files int
	for _, r := range rs {
		e := entry(t, ex, r.Dir)
		total += e.Bytes
		files += e.Count
		k := ""
		if r.KeptIn >= 0 {
			k = t.Display(r.KeptIn)
		}
		items = append(items, removalView{e, k})
	}
	slices.SortStableFunc(items, func(x, y removalView) int {
		switch {
		case x.Bytes > y.Bytes:
			return -1
		case x.Bytes < y.Bytes:
			return 1
		}
		return 0
	})
	if len(items) > 3000 {
		items = items[:3000]
	}

	data := map[string]any{
		"protected": protected, "protect_missing": missingProt,
		"removable": items, "removable_bytes": total, "removable_files": files, "removable_count": len(rs),
	}
	if len(protected) > 0 {
		md, mf, mb := ex.MissingFrom(prot, 200)
		list := []map[string]any{}
		for _, m := range md {
			list = append(list, map[string]any{"path": t.Display(m.Dir), "files": m.Files, "bytes": m.Bytes})
		}
		data["missing"] = list
		data["missing_files"] = mf
		data["missing_bytes"] = mb
	}
	types := []map[string]any{}
	for _, s := range ex.Types(25) {
		types = append(types, map[string]any{"ext": s.Ext, "files": s.Files, "bytes": s.Bytes, "redundant": s.Redundant})
	}
	data["types"] = types

	a.mu.Lock()
	if a.tree == t {
		a.cleanCache = &cleanResult{t, key, data}
	}
	a.mu.Unlock()
	return data, nil
}
