// Package ui is the local web interface: it runs scans, shows the results,
// keeps the user's choices and moves the folders they chose to remove into
// a trash folder on the same share. It listens on 127.0.0.1 only.
package ui

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/taumi007/twintree/internal/analyze"
	"github.com/taumi007/twintree/internal/index"
	"github.com/taumi007/twintree/internal/remote"
	"github.com/taumi007/twintree/internal/scan"
)

// Settings are what the user can change on the start page.
type Settings struct {
	Roots              []string `json:"roots"`
	Workers            int      `json:"workers"`
	Walkers            int      `json:"walkers"`
	Excludes           []string `json:"excludes"`
	UseDefaultExcludes bool     `json:"use_default_excludes"`
	MinSize            string   `json:"min_size"`
	Similar            float64  `json:"similar"`
	MaxPairs           int      `json:"max_pairs"`
	VerifyContent      bool     `json:"verify_content"`

	// Mode "ssh" scans on the NAS itself instead of over the network.
	Mode        string        `json:"mode"`
	SSH         remote.Config `json:"ssh"`
	RemoteRoots []RemoteRoot  `json:"remote_roots"`

	// Protect are folders (display paths) that are kept for sure: nothing
	// in them is offered for removal or moved.
	Protect []string `json:"protect"`
}

// RemoteRoot is a folder on the NAS and where this computer reaches it
// (needed to move folders to the trash; empty = not set yet).
type RemoteRoot struct {
	NAS   string `json:"nas"`
	Local string `json:"local"`
}

func defaultSettings() Settings {
	return Settings{
		Workers: 4, Walkers: 16, UseDefaultExcludes: true,
		MinSize: "1MB", Similar: 0.5, MaxPairs: 500,
		Mode: "local", SSH: remote.Config{User: "root", Port: 22},
		Roots: []string{}, Excludes: []string{}, RemoteRoots: []RemoteRoot{}, Protect: []string{},
	}
}

// Decision values for similar pairs.
const (
	KeepBoth = ""
	RemoveA  = "removeA"
	RemoveB  = "removeB"
)

// Decisions are keyed by folder paths, so they survive a new scan as long as
// the folders are still there.
type Decisions struct {
	Groups map[string]string `json:"groups"` // group key -> path to keep
	Pairs  map[string]string `json:"pairs"`  // "A\nB" -> RemoveA/RemoveB
}

type pairInfo struct {
	diffSummary
	key string
}

type diffSummary struct {
	Same, Changed, Moved, OnlyA, OnlyB int
	BytesA, BytesB                     int64
	AContainsB, BContainsA             bool
}

// job is a long-running scan or clean-up.
type job struct {
	Kind     string `json:"kind"` // "scan" or "apply"
	Progress string `json:"progress"`
	cancel   context.CancelFunc
}

// App is the whole state behind the interface.
type App struct {
	mu      sync.Mutex
	dir     string // data folder (index, settings, choices, trash journal)
	version string

	settings  Settings
	decisions Decisions
	trash     []TrashEntry

	idx        *index.Index
	tree       *analyze.Tree
	groups     []analyze.Group
	pairs      []analyze.Pair
	pinfo      []pairInfo
	byPath     map[string]int    // display path -> folder id
	ex         *analyze.Explorer // built on first use by the browser
	cleanCache *cleanResult

	known     remote.KnownHosts
	password  string // SSH password, only in memory
	pendingFP string // fingerprint shown to the user, waiting for trust

	job      *job
	jobsDone int // counts finished jobs, so the page never misses one
	lastErr  string
	lastMsg  string
}

func (a *App) path(name string) string { return filepath.Join(a.dir, name) }

// New loads what an earlier session left in dir.
func New(dir, version string) (*App, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	a := &App{dir: dir, version: version, settings: defaultSettings()}
	readJSON(a.path("einstellungen.json"), &a.settings)
	if a.settings.Roots == nil {
		a.settings.Roots = []string{}
	}
	if a.settings.Excludes == nil {
		a.settings.Excludes = []string{}
	}
	if a.settings.RemoteRoots == nil {
		a.settings.RemoteRoots = []RemoteRoot{}
	}
	if a.settings.Protect == nil {
		a.settings.Protect = []string{}
	}
	if a.settings.Mode == "" {
		a.settings.Mode = "local"
	}
	readJSON(a.path("ssh_known_hosts.json"), &a.known)
	if a.known == nil {
		a.known = remote.KnownHosts{}
	}
	readJSON(a.path("auswahl.json"), &a.decisions)
	readJSON(a.path("papierkorb.json"), &a.trash)
	if a.decisions.Groups == nil {
		a.decisions.Groups = map[string]string{}
	}
	if a.decisions.Pairs == nil {
		a.decisions.Pairs = map[string]string{}
	}
	if idx, err := index.Load(a.path("index.json.gz")); err == nil && !idx.Incomplete {
		a.idx = idx
		a.analyze()
	}
	return a, nil
}

func readJSON(path string, v any) {
	if b, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(b, v)
	}
}

func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func (a *App) options() analyze.Options {
	min, err := ParseSize(a.settings.MinSize)
	if err != nil {
		min = 1 << 20
	}
	return analyze.Options{MinBytes: min, MinSimilar: a.settings.Similar, MaxPairs: a.settings.MaxPairs}
}

// analyze recomputes groups and pairs from the index. Caller holds a.mu.
func (a *App) analyze() {
	a.ex, a.cleanCache = nil, nil
	if a.idx == nil {
		a.tree, a.groups, a.pairs, a.pinfo, a.byPath = nil, nil, nil, nil, nil
		return
	}
	a.tree = analyze.Build(a.idx)
	a.groups, a.pairs = a.tree.Analyze(a.options())
	a.byPath = make(map[string]int, len(a.tree.Dirs))
	for _, d := range a.tree.Dirs {
		a.byPath[a.tree.Display(d.ID)] = d.ID
	}
	a.pinfo = make([]pairInfo, len(a.pairs))
	for i, p := range a.pairs {
		d := a.tree.Compare(p.A, p.B)
		a.pinfo[i] = pairInfo{
			key: a.tree.Display(p.A) + "\n" + a.tree.Display(p.B),
			diffSummary: diffSummary{
				Same: len(d.Same), Changed: len(d.Changed), Moved: len(d.Moved),
				OnlyA: len(d.OnlyA), OnlyB: len(d.OnlyB), BytesA: d.BytesA, BytesB: d.BytesB,
				AContainsB: d.AContainsB(), BContainsA: d.BContainsA(),
			},
		}
	}
}

func (a *App) groupKey(g analyze.Group) string {
	paths := make([]string, len(g.Dirs))
	for i, d := range g.Dirs {
		paths[i] = a.tree.Display(d)
	}
	sort.Strings(paths)
	return strings.Join(paths, "\n")
}

// suggest picks the copy to keep: the one whose path looks least like a
// backup or copy, then the shallowest, then the shortest.
func (a *App) suggest(g analyze.Group) string {
	best, bestScore := "", 1<<30
	for _, d := range g.Dirs {
		p := a.tree.Display(d)
		score := a.tree.Dirs[d].Depth*10 + len(p)/20 + 1000*copyWords(a.tree.Dirs[d].Path)
		if score < bestScore || (score == bestScore && p < best) {
			best, bestScore = p, score
		}
	}
	return best
}

// copyWords counts the words in a path that suggest a copy or backup.
func copyWords(p string) int {
	n := 0
	for _, w := range strings.FieldsFunc(strings.ToLower(p), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		switch w {
		case "kopie", "copy", "backup", "backups", "sicherung", "sich", "alt", "old", "duplikat",
			"duplicate", "tmp", "temp", "bak", "onedrive", "1", "2", "3":
			n++
		}
	}
	return n
}

// startJob runs fn in the background unless a job is running.
func (a *App) startJob(kind string, fn func(ctx context.Context, j *job) error) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.job != nil {
		return errors.New("es läuft bereits ein Vorgang")
	}
	ctx, cancel := context.WithCancel(context.Background())
	j := &job{Kind: kind, cancel: cancel}
	a.job = j
	a.lastErr, a.lastMsg = "", ""
	go func() {
		err := fn(ctx, j)
		a.mu.Lock()
		defer a.mu.Unlock()
		a.job = nil
		a.jobsDone++
		cancel()
		if err != nil {
			a.lastErr = err.Error()
		}
	}()
	return nil
}

func (a *App) setProgress(j *job, s string) {
	a.mu.Lock()
	j.Progress = s
	a.mu.Unlock()
}

// lineWriter turns the scanner's status lines into job progress.
type lineWriter struct {
	a *App
	j *job
}

func (w lineWriter) Write(p []byte) (int, error) {
	s := string(p)
	if i := strings.LastIndexAny(strings.TrimRight(s, "\n "), "\r\n"); i >= 0 {
		s = s[i+1:]
	}
	if s = strings.TrimSpace(s); s != "" {
		w.a.setProgress(w.j, s)
	}
	return len(p), nil
}

func (a *App) runScan(ctx context.Context, j *job) error {
	a.mu.Lock()
	st := a.settings
	prev := a.idx
	a.mu.Unlock()
	if st.Mode == "ssh" {
		return a.runRemoteScan(ctx, j, st)
	}
	if len(st.Roots) == 0 {
		return errors.New("bitte zuerst mindestens einen Ordner hinzufügen")
	}
	if prev == nil {
		// An interrupted scan still has hashes worth reusing.
		prev, _ = index.Load(a.path("index.json.gz"))
	}
	excludes := append([]string(nil), st.Excludes...)
	if st.UseDefaultExcludes {
		excludes = append(excludes, scan.DefaultExcludes...)
	}
	start := time.Now()
	idx, err := scan.Run(ctx, scan.Options{
		Roots: st.Roots, Excludes: excludes,
		WalkWorkers: st.Walkers, HashWorkers: st.Workers,
		Previous: prev, Progress: lineWriter{a, j}, Version: a.version,
	})
	if idx != nil && idx.Incomplete {
		_ = index.Save(a.path("index.json.gz"), idx)
		return errors.New("Scan abgebrochen. Der bisherige Stand ist gespeichert, ein neuer Scan macht dort weiter")
	}
	if err != nil {
		return err
	}
	a.setProgress(j, "Speichere Index und vergleiche Ordner …")
	if err := index.Save(a.path("index.json.gz"), idx); err != nil {
		return err
	}
	a.mu.Lock()
	a.idx = idx
	a.analyze()
	a.lastMsg = "Scan fertig in " + time.Since(start).Round(time.Second).String() + ": " +
		itoa(len(idx.Files)) + " Dateien, " + scan.FormatBytes(idx.HashedBytes) + " gelesen."
	a.mu.Unlock()
	return nil
}
