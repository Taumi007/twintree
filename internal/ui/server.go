package ui

import (
	"context"
	"crypto/rand"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/taumi007/twintree/internal/analyze"
	"github.com/taumi007/twintree/internal/report"
	"github.com/taumi007/twintree/internal/scan"
)

//go:embed static
var static embed.FS

// Serve starts the interface on 127.0.0.1:port (0 = any free port), calls
// ready with the URL to open and blocks until the user quits or ctx ends.
func Serve(ctx context.Context, a *App, port int, ready func(url string)) error {
	ln, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(port))
	if err != nil {
		return err
	}
	tok := make([]byte, 16)
	if _, err := rand.Read(tok); err != nil {
		return err
	}
	token := hex.EncodeToString(tok)
	host := ln.Addr().String()

	quit := make(chan struct{})
	mux := http.NewServeMux()
	sub, _ := fs.Sub(static, "static")
	mux.Handle("GET /", http.FileServer(http.FS(sub)))
	api := func(pattern string, h func(r *http.Request) (any, error)) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			// Only this page may call: other web pages could otherwise
			// reach a local server (and DNS rebinding would change Host).
			if r.Header.Get("X-Twintree-Token") != token && r.URL.Query().Get("t") != token {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
			v, err := h(r)
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			if err != nil {
				w.WriteHeader(http.StatusBadRequest)
				v = map[string]string{"error": err.Error()}
			}
			_ = json.NewEncoder(w).Encode(v)
		})
	}

	api("GET /api/state", func(r *http.Request) (any, error) { return a.state(), nil })
	api("POST /api/settings", func(r *http.Request) (any, error) {
		var s Settings
		if err := json.NewDecoder(r.Body).Decode(&s); err != nil {
			return nil, err
		}
		return a.saveSettings(s)
	})
	api("GET /api/browse", func(r *http.Request) (any, error) { return browse(r.URL.Query().Get("path")) })
	api("POST /api/ssh/connect", func(r *http.Request) (any, error) {
		var d struct {
			Password string `json:"password"`
		}
		if err := json.NewDecoder(r.Body).Decode(&d); err != nil {
			return nil, err
		}
		return a.sshConnect(r.Context(), d.Password)
	})
	api("POST /api/ssh/trust", func(r *http.Request) (any, error) {
		var d struct {
			Fingerprint string `json:"fingerprint"`
		}
		if err := json.NewDecoder(r.Body).Decode(&d); err != nil {
			return nil, err
		}
		return ok(a.sshTrust(d.Fingerprint))
	})
	api("GET /api/ssh/browse", func(r *http.Request) (any, error) {
		return a.sshBrowse(r.Context(), r.URL.Query().Get("path"))
	})
	api("GET /api/ssh/suggest", func(r *http.Request) (any, error) {
		a.mu.Lock()
		host := a.settings.SSH.Host
		a.mu.Unlock()
		return map[string]string{"local": SuggestLocal(host, r.URL.Query().Get("path"))}, nil
	})
	api("POST /api/scan", func(r *http.Request) (any, error) { return ok(a.startJob("scan", a.runScan)) })
	api("POST /api/cancel", func(r *http.Request) (any, error) {
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.job != nil {
			a.job.cancel()
		}
		return map[string]bool{"ok": true}, nil
	})
	api("GET /api/results", func(r *http.Request) (any, error) { return a.results(), nil })
	api("GET /api/pair", func(r *http.Request) (any, error) {
		i, _ := strconv.Atoi(r.URL.Query().Get("i"))
		return a.pairDiff(i)
	})
	api("POST /api/decide", func(r *http.Request) (any, error) {
		var d struct {
			Kind  string `json:"kind"` // "group" or "pair"
			Key   string `json:"key"`
			Value string `json:"value"`
		}
		if err := json.NewDecoder(r.Body).Decode(&d); err != nil {
			return nil, err
		}
		return ok(a.decide(d.Kind, d.Key, d.Value))
	})
	api("POST /api/suggest", func(r *http.Request) (any, error) { return a.applySuggestions(), nil })
	api("GET /api/plan", func(r *http.Request) (any, error) {
		a.mu.Lock()
		defer a.mu.Unlock()
		return append([]PlanItem{}, a.plan()...), nil
	})
	var results []ApplyResult
	api("POST /api/apply", func(r *http.Request) (any, error) {
		a.mu.Lock()
		results = nil
		a.mu.Unlock()
		return ok(a.startJob("apply", func(ctx context.Context, j *job) error {
			return a.runApply(ctx, j, &results)
		}))
	})
	api("GET /api/apply", func(r *http.Request) (any, error) {
		a.mu.Lock()
		defer a.mu.Unlock()
		return append([]ApplyResult{}, results...), nil
	})
	api("GET /api/trash", func(r *http.Request) (any, error) {
		a.mu.Lock()
		defer a.mu.Unlock()
		out := append([]TrashEntry{}, a.trash...)
		for i := range out {
			out[i].Files = nil
		}
		sort.Slice(out, func(i, j int) bool { return out[i].Moved.After(out[j].Moved) })
		return out, nil
	})
	api("POST /api/trash", func(r *http.Request) (any, error) {
		var d struct {
			Action string   `json:"action"` // "restore" or "purge"
			IDs    []string `json:"ids"`
		}
		if err := json.NewDecoder(r.Body).Decode(&d); err != nil {
			return nil, err
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.job != nil {
			return nil, errors.New("bitte warten, bis der laufende Vorgang fertig ist")
		}
		var errs []string
		for _, id := range d.IDs {
			var err error
			if d.Action == "restore" {
				err = a.restore(id)
			} else {
				err = a.purge(id)
			}
			if err != nil {
				errs = append(errs, err.Error())
			}
		}
		if len(errs) > 0 {
			return nil, errors.New(strings.Join(errs, "; "))
		}
		return map[string]bool{"ok": true}, nil
	})
	api("GET /api/x/dir", func(r *http.Request) (any, error) { return a.xDir(r.URL.Query().Get("path")) })
	api("GET /api/x/info", func(r *http.Request) (any, error) { return a.xInfo(r.URL.Query().Get("path")) })
	api("GET /api/x/file", func(r *http.Request) (any, error) {
		i, err := strconv.Atoi(r.URL.Query().Get("i"))
		if err != nil {
			return nil, err
		}
		return a.xFileInfo(i, r.URL.Query().Get("dir"))
	})
	api("GET /api/x/search", func(r *http.Request) (any, error) { return a.xSearch(r.URL.Query().Get("q")) })
	api("POST /api/x/trash", func(r *http.Request) (any, error) {
		var d struct {
			Path string `json:"path"`
		}
		if err := json.NewDecoder(r.Body).Decode(&d); err != nil {
			return nil, err
		}
		return ok(a.startJob("apply", func(ctx context.Context, j *job) error {
			return a.runTrash(ctx, j, []string{d.Path}, false)
		}))
	})
	api("POST /api/x/move", func(r *http.Request) (any, error) {
		var d struct {
			Path string `json:"path"`
			Dest string `json:"dest"`
		}
		if err := json.NewDecoder(r.Body).Decode(&d); err != nil {
			return nil, err
		}
		return ok(a.startJob("move", func(ctx context.Context, j *job) error { return a.runXMove(ctx, j, d.Path, d.Dest) }))
	})
	api("GET /api/clean", func(r *http.Request) (any, error) { return a.clean() })
	api("POST /api/protect", func(r *http.Request) (any, error) {
		var d struct {
			Path string `json:"path"`
			On   bool   `json:"on"`
		}
		if err := json.NewDecoder(r.Body).Decode(&d); err != nil {
			return nil, err
		}
		return a.protect(d.Path, d.On)
	})
	api("POST /api/clean/trash", func(r *http.Request) (any, error) {
		var d struct {
			Paths []string `json:"paths"`
		}
		if err := json.NewDecoder(r.Body).Decode(&d); err != nil {
			return nil, err
		}
		return ok(a.startJob("apply", func(ctx context.Context, j *job) error { return a.runTrash(ctx, j, d.Paths, true) }))
	})
	mux.HandleFunc("GET /export/{name}", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("t") != token {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		a.export(w, r.PathValue("name"))
	})
	api("POST /api/quit", func(r *http.Request) (any, error) {
		go func() {
			time.Sleep(200 * time.Millisecond)
			close(quit)
		}()
		return map[string]bool{"ok": true}, nil
	})

	srv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Host != host && r.Host != strings.Replace(host, "127.0.0.1", "localhost", 1) {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
			mux.ServeHTTP(w, r)
		}),
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		select {
		case <-quit:
		case <-ctx.Done(): // Ctrl+C in the terminal
		}
		a.mu.Lock()
		if a.job != nil {
			a.job.cancel()
		}
		a.mu.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	}()
	ready("http://" + host + "/#t=" + token)
	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func ok(err error) (any, error) {
	if err != nil {
		return nil, err
	}
	return map[string]bool{"ok": true}, nil
}

type stateView struct {
	Version     string    `json:"version"`
	DataDir     string    `json:"data_dir"`
	Settings    Settings  `json:"settings"`
	Defaults    []string  `json:"default_excludes"`
	Remote      string    `json:"remote"`
	Connected   bool      `json:"connected"`
	Job         *job      `json:"job"`
	JobsDone    int       `json:"jobs_done"`
	Error       string    `json:"error"`
	Message     string    `json:"message"`
	HasIndex    bool      `json:"has_index"`
	Scanned     time.Time `json:"scanned"`
	Roots       []string  `json:"roots"`
	Files       int       `json:"files"`
	Bytes       string    `json:"bytes"`
	Groups      int       `json:"groups"`
	Pairs       int       `json:"pairs"`
	Decided     int       `json:"decided"`
	PlanCount   int       `json:"plan_count"`
	PlanBytes   string    `json:"plan_bytes"`
	TrashCount  int       `json:"trash_count"`
	TrashBytes  string    `json:"trash_bytes"`
	ScanErrors  []string  `json:"scan_errors"`
	ErrorsTotal int       `json:"errors_total"`
}

func (a *App) state() stateView {
	a.mu.Lock()
	defer a.mu.Unlock()
	v := stateView{
		Version: a.version, DataDir: a.dir, Settings: a.settings, Defaults: scan.DefaultExcludes,
		Error: a.lastErr, Message: a.lastMsg, TrashCount: len(a.trash), JobsDone: a.jobsDone,
	}
	if a.job != nil {
		j := *a.job
		v.Job = &j
	}
	v.Connected = a.password != "" || a.settings.SSH.KeyFile != ""
	var tb int64
	for _, e := range a.trash {
		tb += e.Bytes
	}
	v.TrashBytes = scan.FormatBytes(tb)
	if a.idx != nil {
		v.HasIndex = true
		v.Remote = a.idx.Remote
		v.Scanned = a.idx.Created
		v.Roots = a.idx.Roots
		v.Files = len(a.idx.Files)
		var b int64
		for i := range a.idx.Files {
			b += a.idx.Files[i].Size
		}
		v.Bytes = scan.FormatBytes(b)
		v.Groups, v.Pairs = len(a.groups), len(a.pairs)
		v.ErrorsTotal = len(a.idx.Errors)
		v.ScanErrors = a.idx.Errors
		if len(v.ScanErrors) > 100 {
			v.ScanErrors = v.ScanErrors[:100]
		}
		var pb int64
		for _, it := range a.plan() {
			if it.Conflict == "" {
				v.PlanCount++
				pb += it.Bytes
			}
		}
		v.PlanBytes = scan.FormatBytes(pb)
		for _, g := range a.groups {
			if _, ok := a.decisions.Groups[a.groupKey(g)]; ok {
				v.Decided++
			}
		}
		for _, p := range a.pinfo {
			if a.decisions.Pairs[p.key] != "" {
				v.Decided++
			}
		}
	}
	return v
}

func (a *App) saveSettings(s Settings) (any, error) {
	if _, err := ParseSize(s.MinSize); err != nil {
		return nil, err
	}
	if s.Similar <= 0 || s.Similar > 1 {
		return nil, errors.New("Ähnlichkeit muss zwischen 1 und 100 % liegen")
	}
	s.Workers = clamp(s.Workers, 1, 64)
	s.Walkers = clamp(s.Walkers, 1, 128)
	s.MaxPairs = clamp(s.MaxPairs, 10, 100000)
	roots := []string{}
	for _, r := range s.Roots {
		if r = strings.TrimSpace(r); r != "" {
			roots = append(roots, r)
		}
	}
	s.Roots = roots
	ex := []string{}
	for _, e := range s.Excludes {
		if e = strings.TrimSpace(e); e != "" {
			ex = append(ex, e)
		}
	}
	s.Excludes = ex
	if s.Mode != "ssh" {
		s.Mode = "local"
	}
	s.SSH.Host = strings.TrimSpace(s.SSH.Host)
	s.SSH.User = strings.TrimSpace(s.SSH.User)
	if s.SSH.User == "" {
		s.SSH.User = "root"
	}
	if s.SSH.Port <= 0 || s.SSH.Port > 65535 {
		s.SSH.Port = 22
	}
	s.SSH.KeyFile = strings.TrimSpace(s.SSH.KeyFile)
	rr := []RemoteRoot{}
	seen := map[string]bool{}
	for _, r := range s.RemoteRoots {
		r.NAS, r.Local = strings.TrimSpace(r.NAS), strings.TrimSpace(r.Local)
		if r.NAS != "" && !seen[r.NAS] {
			seen[r.NAS] = true
			rr = append(rr, r)
		}
	}
	s.RemoteRoots = rr
	prot := []string{}
	for _, p := range s.Protect {
		if p = strings.TrimSpace(p); p != "" {
			prot = append(prot, p)
		}
	}
	s.Protect = prot
	a.mu.Lock()
	defer a.mu.Unlock()
	reanalyze := s.MinSize != a.settings.MinSize || s.Similar != a.settings.Similar || s.MaxPairs != a.settings.MaxPairs
	if s.SSH.Host != a.settings.SSH.Host || s.SSH.User != a.settings.SSH.User || s.SSH.Port != a.settings.SSH.Port {
		a.password = "" // another NAS or user: ask again
	}
	remap := fmt.Sprint(s.RemoteRoots) != fmt.Sprint(a.settings.RemoteRoots)
	a.settings = s
	if a.job == nil {
		if remap && a.idx != nil && a.idx.Remote != "" {
			if warn := a.remap(); len(warn) > 0 {
				a.lastMsg = strings.Join(warn, " ")
			}
		} else if reanalyze {
			a.analyze()
		}
	}
	return s, writeJSON(a.path("einstellungen.json"), s)
}

func clamp(v, lo, hi int) int {
	return max(lo, min(hi, v))
}

type folderView struct {
	Path    string `json:"path"`
	Suggest bool   `json:"suggest,omitempty"`
}

type groupView struct {
	Key         string       `json:"key"`
	Kind        string       `json:"kind"`
	Count       int          `json:"count"`
	Bytes       string       `json:"bytes"`
	Reclaim     string       `json:"reclaim"`
	ReclaimRaw  int64        `json:"reclaim_raw"`
	Folders     []folderView `json:"folders"`
	Keep        string       `json:"keep"`
	SuggestPath string       `json:"suggest"`
}

type pairView struct {
	I          int    `json:"i"`
	Key        string `json:"key"`
	A          string `json:"a"`
	B          string `json:"b"`
	Similarity int    `json:"similarity"`
	Shared     string `json:"shared"`
	SharedRaw  int64  `json:"shared_raw"`
	SizeA      string `json:"size_a"`
	SizeB      string `json:"size_b"`
	CountA     int    `json:"count_a"`
	CountB     int    `json:"count_b"`
	Same       int    `json:"same"`
	Changed    int    `json:"changed"`
	Moved      int    `json:"moved"`
	OnlyA      int    `json:"only_a"`
	OnlyB      int    `json:"only_b"`
	AContainsB bool   `json:"a_contains_b"`
	BContainsA bool   `json:"b_contains_a"`
	Decision   string `json:"decision"`
}

func (a *App) results() map[string]any {
	a.mu.Lock()
	defer a.mu.Unlock()
	groups := []groupView{}
	pairs := []pairView{}
	if a.tree == nil {
		return map[string]any{"groups": groups, "pairs": pairs}
	}
	for _, g := range a.groups {
		sug := a.suggest(g)
		gv := groupView{
			Key: a.groupKey(g), Count: g.Count, Bytes: scan.FormatBytes(g.Bytes),
			Reclaim: scan.FormatBytes(g.Reclaimable()), ReclaimRaw: g.Reclaimable(), SuggestPath: sug,
		}
		gv.Kind = "identisch"
		if g.Kind == analyze.SameContent {
			gv.Kind = "gleicher Inhalt"
		}
		gv.Keep = a.decisions.Groups[gv.Key]
		for _, d := range g.Dirs {
			p := a.tree.Display(d)
			gv.Folders = append(gv.Folders, folderView{Path: p, Suggest: p == sug})
		}
		groups = append(groups, gv)
	}
	for i, p := range a.pairs {
		pi := a.pinfo[i]
		da, db := a.tree.Dirs[p.A], a.tree.Dirs[p.B]
		pairs = append(pairs, pairView{
			I: i, Key: pi.key, A: a.tree.Display(p.A), B: a.tree.Display(p.B),
			Similarity: int(p.Similarity*100 + 0.5), Shared: scan.FormatBytes(p.Shared), SharedRaw: p.Shared,
			SizeA: scan.FormatBytes(da.Bytes), SizeB: scan.FormatBytes(db.Bytes),
			CountA: da.Count, CountB: db.Count,
			Same: pi.Same, Changed: pi.Changed, Moved: pi.Moved, OnlyA: pi.OnlyA, OnlyB: pi.OnlyB,
			AContainsB: pi.AContainsB, BContainsA: pi.BContainsA,
			Decision: a.decisions.Pairs[pi.key],
		})
	}
	return map[string]any{"groups": groups, "pairs": pairs}
}

func (a *App) pairDiff(i int) (any, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.tree == nil || i < 0 || i >= len(a.pairs) {
		return nil, errors.New("Paar nicht gefunden")
	}
	d := a.tree.Compare(a.pairs[i].A, a.pairs[i].B)
	cut := func(l []string) []string {
		if len(l) > 1000 {
			return append(l[:1000:1000], fmt.Sprintf("… und %d weitere", len(l)-1000))
		}
		if l == nil {
			return []string{}
		}
		return l
	}
	moved := make([]string, len(d.Moved))
	for i, m := range d.Moved {
		moved[i] = m.A + "  →  " + m.B
	}
	return map[string][]string{
		"changed": cut(d.Changed), "only_a": cut(d.OnlyA), "only_b": cut(d.OnlyB), "moved": cut(moved),
	}, nil
}

func (a *App) decide(kind, key, value string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	switch kind {
	case "group":
		if value == "" {
			delete(a.decisions.Groups, key)
		} else {
			a.decisions.Groups[key] = value
		}
	case "pair":
		if value != KeepBoth && value != RemoveA && value != RemoveB {
			return errors.New("ungültige Auswahl")
		}
		if value == KeepBoth {
			delete(a.decisions.Pairs, key)
		} else {
			a.decisions.Pairs[key] = value
		}
	default:
		return errors.New("ungültige Auswahl")
	}
	return writeJSON(a.path("auswahl.json"), a.decisions)
}

func (a *App) applySuggestions() map[string]int {
	a.mu.Lock()
	defer a.mu.Unlock()
	n := 0
	for _, g := range a.groups {
		k := a.groupKey(g)
		if _, ok := a.decisions.Groups[k]; !ok {
			a.decisions.Groups[k] = a.suggest(g)
			n++
		}
	}
	_ = writeJSON(a.path("auswahl.json"), a.decisions)
	return map[string]int{"count": n}
}

func (a *App) export(w http.ResponseWriter, name string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.tree == nil {
		http.Error(w, "Noch kein Scan vorhanden.", http.StatusNotFound)
		return
	}
	data := &report.Data{Tree: a.tree, Groups: a.groups, Pairs: a.pairs, Options: a.options(), Version: a.version}
	switch name {
	case "twintree-bericht.html":
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="twintree-bericht.html"`)
		_ = report.HTML(w, data)
	case "twintree-liste.csv":
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="twintree-liste.csv"`)
		_ = report.CSV(w, data)
	default:
		http.NotFound(w, nil)
	}
}

type browseEntry struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

// browse lists the subfolders of path, or useful starting points if path
// is empty. Network shares on Windows (\\server\share) must be typed in:
// a server's shares cannot be listed like a folder.
func browse(path string) (any, error) {
	out := map[string]any{"path": path, "parent": "", "dirs": []browseEntry{}}
	var dirs []browseEntry
	if path == "" {
		home, _ := os.UserHomeDir()
		switch runtime.GOOS {
		case "windows":
			for c := 'A'; c <= 'Z'; c++ {
				p := string(c) + `:\`
				if _, err := os.Stat(p); err == nil {
					dirs = append(dirs, browseEntry{Name: p, Path: p})
				}
			}
		case "darwin":
			if es, err := os.ReadDir("/Volumes"); err == nil {
				for _, e := range es {
					if e.IsDir() || e.Type()&os.ModeSymlink != 0 {
						dirs = append(dirs, browseEntry{Name: e.Name() + " (Laufwerk)", Path: "/Volumes/" + e.Name()})
					}
				}
			}
		default:
			for _, p := range []string{"/", "/mnt", "/media"} {
				if _, err := os.Stat(p); err == nil {
					dirs = append(dirs, browseEntry{Name: p, Path: p})
				}
			}
		}
		if home != "" {
			dirs = append(dirs, browseEntry{Name: "Benutzerordner", Path: home})
		}
		out["dirs"] = dirs
		return out, nil
	}
	es, err := os.ReadDir(path)
	if err != nil {
		return nil, fmt.Errorf("Ordner nicht lesbar: %w", err)
	}
	for _, e := range es {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") || e.Name() == scan.TrashDir {
			continue
		}
		dirs = append(dirs, browseEntry{Name: e.Name(), Path: filepath.Join(path, e.Name())})
	}
	sort.Slice(dirs, func(i, j int) bool { return strings.ToLower(dirs[i].Name) < strings.ToLower(dirs[j].Name) })
	if dirs == nil {
		dirs = []browseEntry{}
	}
	out["dirs"] = dirs
	if parent := filepath.Dir(path); parent != path {
		out["parent"] = parent
	} else {
		out["parent"] = "" // back to the start points
	}
	return out, nil
}

// ParseSize reads sizes like 500KB, 10MB or 1,5GB (base 1024).
func ParseSize(s string) (int64, error) {
	t := strings.ToUpper(strings.TrimSpace(s))
	t = strings.ReplaceAll(t, ",", ".")
	mult := int64(1)
	for _, u := range []struct {
		suffix string
		mult   int64
	}{{"TB", 1 << 40}, {"GB", 1 << 30}, {"MB", 1 << 20}, {"KB", 1 << 10}, {"B", 1}} {
		if strings.HasSuffix(t, u.suffix) {
			mult = u.mult
			t = strings.TrimSpace(strings.TrimSuffix(t, u.suffix))
			break
		}
	}
	v, err := strconv.ParseFloat(t, 64)
	if err != nil || v < 0 {
		return 0, fmt.Errorf("ungültige Größe %q", s)
	}
	return int64(v * float64(mult)), nil
}
