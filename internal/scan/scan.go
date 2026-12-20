package scan

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/taumi007/twintree/internal/index"
)

// edge is how much of the start and the end of a file the partial hash reads.
const edge = 64 << 10

// Options control a scan.
type Options struct {
	Roots       []string
	Excludes    []string
	WalkWorkers int // directories listed in parallel
	HashWorkers int // files read in parallel
	// FullHash hashes every file completely instead of only the candidates.
	// Slower, but the index can then be compared with other indexes.
	FullHash bool
	// Previous is an earlier index whose hashes are reused for files whose
	// path, size and modification time are unchanged.
	Previous *index.Index
	// Progress receives a status line about once a second (may be nil).
	Progress io.Writer
	Version  string
}

// Run scans the roots and returns the index.
func Run(ctx context.Context, opt Options) (*index.Index, error) {
	roots := make([]string, len(opt.Roots))
	for i, r := range opt.Roots {
		abs, err := filepath.Abs(r)
		if err != nil {
			return nil, err
		}
		st, err := os.Stat(abs)
		if err != nil {
			return nil, fmt.Errorf("Ordner nicht erreichbar: %w", err)
		}
		if !st.IsDir() {
			return nil, fmt.Errorf("%s ist kein Ordner", abs)
		}
		roots[i] = abs
	}
	host, _ := os.Hostname()
	idx := &index.Index{
		Version:  index.FormatVersion,
		Tool:     "twintree " + opt.Version,
		Created:  time.Now().UTC(),
		Host:     host,
		Roots:    roots,
		FullHash: opt.FullHash,
	}

	idx.Excludes = opt.Excludes

	// Phase 1: list everything (metadata only).
	w := newWalker(ctx, roots, append([]string{TrashDir}, opt.Excludes...))
	stop := ticker(opt.Progress, func() string {
		return fmt.Sprintf("Phase 1/3 Struktur: %d Ordner, %d Dateien, %s",
			w.nDirs.Load(), w.nFiles.Load(), FormatBytes(w.nBytes.Load()))
	})
	w.run(opt.WalkWorkers)
	stop()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	files := w.files
	idx.Errors = w.errors
	// A stable order keeps indexes comparable and reports deterministic.
	sort.Slice(files, func(i, j int) bool {
		if files[i].Root != files[j].Root {
			return files[i].Root < files[j].Root
		}
		return files[i].Path < files[j].Path
	})
	idx.Files = files

	reuseCache(idx, opt.Previous)

	h := &hasher{idx: idx, workers: opt.HashWorkers, progress: opt.Progress}

	if opt.FullHash {
		var all []int
		for i := range files {
			if files[i].Size > 0 && files[i].Full == "" {
				all = append(all, i)
			}
		}
		h.run(ctx, "Phase 3/3 Inhalt (vollständig)", all, true)
		return finish(ctx, idx)
	}

	// Phase 2: only files sharing their size with another file can be
	// duplicates. Small ones are hashed completely right away, large ones
	// only at both ends.
	bySize := map[int64][]int{}
	for i := range files {
		if files[i].Size > 0 {
			bySize[files[i].Size] = append(bySize[files[i].Size], i)
		}
	}
	var partial []int
	for size, group := range bySize {
		if len(group) < 2 {
			continue
		}
		for _, i := range group {
			f := &files[i]
			if (size <= 2*edge && f.Full != "") || (size > 2*edge && f.Partial != "") {
				continue
			}
			partial = append(partial, i)
		}
	}
	sort.Ints(partial)
	h.run(ctx, "Phase 2/3 Vorprüfung", partial, false)
	if ctx.Err() != nil {
		return finish(ctx, idx)
	}

	// Phase 3: hash completely where size and both ends agree.
	type key struct {
		size int64
		part string
	}
	byPartial := map[key][]int{}
	for size, group := range bySize {
		if len(group) < 2 || size <= 2*edge {
			continue
		}
		for _, i := range group {
			f := &files[i]
			if f.Err != "" {
				continue
			}
			byPartial[key{size, f.Partial}] = append(byPartial[key{size, f.Partial}], i)
		}
	}
	var full []int
	for _, group := range byPartial {
		if len(group) < 2 {
			continue
		}
		for _, i := range group {
			if files[i].Full == "" {
				full = append(full, i)
			}
		}
	}
	sort.Ints(full)
	h.run(ctx, "Phase 3/3 Inhalt", full, true)
	return finish(ctx, idx)
}

// finish marks a cancelled scan as incomplete; its hashes are still worth
// saving for the next run.
func finish(ctx context.Context, idx *index.Index) (*index.Index, error) {
	if err := ctx.Err(); err != nil {
		idx.Incomplete = true
		return idx, err
	}
	return idx, nil
}

// reuseCache copies hashes from prev for files that look unchanged.
func reuseCache(idx *index.Index, prev *index.Index) {
	if prev == nil {
		return
	}
	type key struct {
		root, path string
	}
	cache := make(map[key]*index.File, len(prev.Files))
	for i := range prev.Files {
		f := &prev.Files[i]
		if f.Err == "" && (f.Partial != "" || f.Full != "") && f.Root < len(prev.Roots) {
			cache[key{prev.Roots[f.Root], f.Path}] = f
		}
	}
	for i := range idx.Files {
		f := &idx.Files[i]
		c, ok := cache[key{idx.Roots[f.Root], f.Path}]
		if ok && c.Size == f.Size && c.MTime == f.MTime {
			f.Partial, f.Full = c.Partial, c.Full
		}
	}
}

type hasher struct {
	idx      *index.Index
	workers  int
	progress io.Writer
	errMu    sync.Mutex
}

// run hashes the given files: completely if full is set (or the file is
// small), otherwise only both ends.
func (h *hasher) run(ctx context.Context, label string, which []int, full bool) {
	files := h.idx.Files
	var total int64
	for _, i := range which {
		if full || files[i].Size <= 2*edge {
			total += files[i].Size
		} else {
			total += 2 * edge
		}
	}
	var done, count atomic.Int64
	start := time.Now()
	stop := ticker(h.progress, func() string {
		d := done.Load()
		line := fmt.Sprintf("%s: %d/%d Dateien, %s von %s", label, count.Load(), len(which),
			FormatBytes(d), FormatBytes(total))
		if el := time.Since(start).Seconds(); el > 2 && d > 0 {
			rate := float64(d) / el
			line += fmt.Sprintf(", %s/s", FormatBytes(int64(rate)))
			if rest := float64(total-d) / rate; rest > 1 {
				line += ", noch ca. " + (time.Duration(rest) * time.Second).Round(time.Second).String()
			}
		}
		return line
	})
	defer stop()

	jobs := make(chan int)
	var wg sync.WaitGroup
	workers := h.workers
	if workers < 1 {
		workers = 1
	}
	for n := 0; n < workers; n++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			buf := make([]byte, 1<<20)
			for i := range jobs {
				f := &files[i]
				abs := filepath.Join(h.idx.Roots[f.Root], filepath.FromSlash(f.Path))
				var err error
				if full || f.Size <= 2*edge {
					f.Full, err = hashFull(abs, buf, &done)
				} else {
					f.Partial, err = hashPartial(abs, f.Size, buf)
					done.Add(2 * edge)
				}
				if err != nil {
					f.Err = err.Error()
					f.Full, f.Partial = "", ""
					h.errMu.Lock()
					h.idx.Errors = append(h.idx.Errors, abs+": "+err.Error())
					h.errMu.Unlock()
				}
				count.Add(1)
			}
		}()
	}
	for _, i := range which {
		if ctx.Err() != nil {
			break
		}
		jobs <- i
	}
	close(jobs)
	wg.Wait()
	h.idx.HashedBytes += done.Load()
}

type countingWriter struct {
	w io.Writer
	n *atomic.Int64
}

func (c countingWriter) Write(p []byte) (int, error) {
	c.n.Add(int64(len(p)))
	return c.w.Write(p)
}

func hashFull(path string, buf []byte, done *atomic.Int64) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	sum := sha256.New()
	if _, err := io.CopyBuffer(countingWriter{sum, done}, f, buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(sum.Sum(nil)), nil
}

func hashPartial(path string, size int64, buf []byte) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	sum := sha256.New()
	var sz [8]byte
	binary.LittleEndian.PutUint64(sz[:], uint64(size))
	sum.Write(sz[:])
	b := buf[:edge]
	if _, err := f.ReadAt(b, 0); err != nil {
		return "", err
	}
	sum.Write(b)
	if _, err := f.ReadAt(b, size-edge); err != nil {
		return "", err
	}
	sum.Write(b)
	return hex.EncodeToString(sum.Sum(nil)[:16]), nil
}

// ticker calls line about once a second and writes it to w, overwriting the
// previous status line. The returned function prints a final line and stops.
func ticker(w io.Writer, line func() string) (stop func()) {
	if w == nil {
		return func() {}
	}
	quit := make(chan struct{})
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		t := time.NewTicker(time.Second)
		defer t.Stop()
		last := 0
		// Pad with spaces instead of ANSI escapes: plain Windows consoles
		// would print those literally.
		show := func(end string) {
			l := line()
			pad := ""
			if n := last - len([]rune(l)); n > 0 {
				pad = strings.Repeat(" ", n)
			}
			last = len([]rune(l))
			fmt.Fprintf(w, "\r%s%s%s", l, pad, end)
		}
		for {
			select {
			case <-t.C:
				show("")
			case <-quit:
				show("\n")
				return
			}
		}
	}()
	return func() {
		close(quit)
		<-finished
	}
}

// FormatBytes renders a byte count for people (base 1024, German decimals).
func FormatBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	s := fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "KMGTPE"[exp])
	return replaceDot(s)
}

func replaceDot(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c == '.' {
			b[i] = ','
		}
	}
	return string(b)
}
