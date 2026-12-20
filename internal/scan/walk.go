// Package scan walks one or more roots and hashes only what is needed to
// tell files apart, so that as little content as possible crosses the
// network.
package scan

import (
	"context"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/taumi007/twintree/internal/index"
)

// DefaultExcludes are names (matched case-insensitively against each file or
// folder name) of system and metadata files that differ between copies of
// the same folder and would only hide real duplicates.
var DefaultExcludes = []string{
	".DS_Store", "._*", ".AppleDouble", ".AppleDB", ".AppleDesktop",
	".Spotlight-V100", ".Trashes", ".fseventsd", ".TemporaryItems",
	"Thumbs.db", "ehthumbs.db", "desktop.ini", "$RECYCLE.BIN",
	"System Volume Information", "@eaDir", "#recycle", "#snapshot",
	".snapshot", ".snapshots", ".zfs", ".@__thumb", ".streams",
	"~$*", ".~lock.*",
}

// TrashDir is where twintree moves folders the user chose to remove. It is
// never scanned.
const TrashDir = "_twintree_Papierkorb"

type matcher []string

func newMatcher(patterns []string) matcher {
	m := make(matcher, 0, len(patterns))
	for _, p := range patterns {
		if p = strings.TrimSpace(p); p != "" {
			m = append(m, strings.ToLower(p))
		}
	}
	return m
}

func (m matcher) match(name string) bool {
	name = strings.ToLower(name)
	for _, p := range m {
		if ok, _ := path.Match(p, name); ok {
			return true
		}
	}
	return false
}

type dirJob struct {
	root int
	rel  string // '/' separated, "" for the root itself
}

type walker struct {
	ctx     context.Context
	roots   []string
	exclude matcher

	mu      sync.Mutex
	cond    *sync.Cond
	queue   []dirJob
	pending int // directories queued or being read

	files  []index.File
	errors []string

	nFiles atomic.Int64
	nDirs  atomic.Int64
	nBytes atomic.Int64
}

// newWalker prepares a listing of all regular files below the roots.
// Symlinks are not followed.
func newWalker(ctx context.Context, roots []string, exclude []string) *walker {
	w := &walker{ctx: ctx, roots: roots, exclude: newMatcher(exclude)}
	w.cond = sync.NewCond(&w.mu)
	for i := range roots {
		w.queue = append(w.queue, dirJob{root: i})
	}
	w.pending = len(w.queue)
	return w
}

// run reads `workers` directories in parallel, which hides most of the
// per-request latency of SMB, above all over a VPN.
func (w *walker) run(workers int) {
	if workers < 1 {
		workers = 1
	}
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w.work()
		}()
	}
	wg.Wait()
}

func (w *walker) work() {
	for {
		w.mu.Lock()
		for len(w.queue) == 0 && w.pending > 0 {
			w.cond.Wait()
		}
		if len(w.queue) == 0 {
			w.mu.Unlock()
			return
		}
		job := w.queue[len(w.queue)-1]
		w.queue = w.queue[:len(w.queue)-1]
		w.mu.Unlock()

		var dirs []dirJob
		var files []index.File
		var errs []string
		if w.ctx.Err() == nil {
			dirs, files, errs = w.readDir(job)
		}

		w.mu.Lock()
		w.queue = append(w.queue, dirs...)
		w.pending += len(dirs) - 1
		w.files = append(w.files, files...)
		w.errors = append(w.errors, errs...)
		w.cond.Broadcast()
		w.mu.Unlock()
	}
}

func (w *walker) readDir(job dirJob) (dirs []dirJob, files []index.File, errs []string) {
	abs := filepath.Join(w.roots[job.root], filepath.FromSlash(job.rel))
	entries, err := os.ReadDir(abs)
	w.nDirs.Add(1)
	if err != nil {
		errs = append(errs, abs+": "+err.Error())
		// ReadDir may still have returned part of the listing.
	}
	for _, e := range entries {
		name := e.Name()
		if w.exclude.match(name) {
			continue
		}
		rel := name
		if job.rel != "" {
			rel = job.rel + "/" + name
		}
		switch t := e.Type(); {
		case t&fs.ModeSymlink != 0:
			continue
		case t.IsDir():
			dirs = append(dirs, dirJob{root: job.root, rel: rel})
		case t.IsRegular():
			info, err := e.Info()
			if err != nil {
				errs = append(errs, filepath.Join(abs, name)+": "+err.Error())
				continue
			}
			files = append(files, index.File{
				Root:  job.root,
				Path:  rel,
				Size:  info.Size(),
				MTime: info.ModTime().UnixNano(),
			})
			w.nFiles.Add(1)
			w.nBytes.Add(info.Size())
		}
	}
	return dirs, files, errs
}
