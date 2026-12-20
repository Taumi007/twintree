// Command twintree finds duplicate and similar folder trees, for example on
// a NAS that has collected several copies of the same folders over the
// years. It compares content only, never dates.
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/taumi007/twintree/internal/analyze"
	"github.com/taumi007/twintree/internal/index"
	"github.com/taumi007/twintree/internal/report"
	"github.com/taumi007/twintree/internal/scan"
)

// version is set at build time with -ldflags "-X main.version=…".
var version = "dev"

const (
	defaultIndex  = "twintree-index.json.gz"
	defaultReport = "twintree-bericht.html"
)

const usage = `twintree – doppelte und ähnliche Ordner finden

Aufruf:
  twintree                         fragt nach den Ordnern und erledigt alles
  twintree scan [Optionen] ORDNER…   Struktur einlesen und Inhalte prüfen → Index
  twintree report [Optionen] [INDEX] Bericht aus einem Index erstellen
  twintree run [Optionen] ORDNER…    scan + report + Bericht öffnen
  twintree version

Beispiele:
  twintree run \\truenas\daten
  twintree run /Volumes/daten
  twintree scan -o nas.json.gz /Volumes/daten /Volumes/archiv
  twintree report -similar 0.6 -csv liste.csv nas.json.gz

"twintree scan -h" bzw. "twintree report -h" zeigt alle Optionen.
`

type scanFlags struct {
	out      *string
	walkers  *int
	hashers  *int
	full     *bool
	fresh    *bool
	excludes *multiFlag
	noDef    *bool
}

func addScanFlags(fs *flag.FlagSet) scanFlags {
	ex := &multiFlag{}
	fs.Var(ex, "exclude", "Datei- oder Ordnernamen ignorieren (Muster wie *.tmp, mehrfach möglich)")
	return scanFlags{
		out:      fs.String("o", defaultIndex, "Indexdatei"),
		walkers:  fs.Int("walkers", 16, "Ordner, die gleichzeitig gelesen werden"),
		hashers:  fs.Int("workers", 4, "Dateien, die gleichzeitig gelesen werden (Netzwerk: 2–4, auf der NAS: Anzahl Platten)"),
		full:     fs.Bool("full", false, "jede Datei vollständig hashen (langsam, nur für Spezialfälle)"),
		fresh:    fs.Bool("fresh", false, "Hashes aus einem vorhandenen Index nicht wiederverwenden"),
		excludes: ex,
		noDef:    fs.Bool("no-default-excludes", false, "System-Dateien (.DS_Store, Thumbs.db, @eaDir …) nicht automatisch ignorieren"),
	}
}

type reportFlags struct {
	out      *string
	csv      *string
	minSize  *string
	similar  *float64
	maxPairs *int
	open     *bool
}

func addReportFlags(fs *flag.FlagSet, open bool) reportFlags {
	return reportFlags{
		out:      fs.String("report", defaultReport, "HTML-Bericht"),
		csv:      fs.String("csv", "", "zusätzlich eine CSV-Liste schreiben (für Excel)"),
		minSize:  fs.String("min-size", "1MB", "kleinere Ordner ignorieren (z.B. 500KB, 10MB, 1GB)"),
		similar:  fs.Float64("similar", 0.5, "ähnliche Ordner ab dieser Ähnlichkeit melden (0–1)"),
		maxPairs: fs.Int("max-pairs", 500, "höchstens so viele ähnliche Paare zeigen"),
		open:     fs.Bool("open", open, "Bericht danach im Browser öffnen"),
	}
}

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()

	args := os.Args[1:]
	var err error
	if len(args) == 0 {
		err = interactive(ctx)
	} else {
		switch args[0] {
		case "scan":
			err = cmdScan(ctx, args[1:])
		case "report":
			err = cmdReport(args[1:])
		case "run":
			err = cmdRun(ctx, args[1:])
		case "version", "-version", "--version":
			fmt.Println("twintree", version)
		case "help", "-h", "-help", "--help":
			fmt.Print(usage)
		default:
			fmt.Fprint(os.Stderr, usage)
			os.Exit(2)
		}
	}
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			os.Exit(0)
		}
		fmt.Fprintln(os.Stderr, "Fehler:", err)
		if len(args) == 0 {
			waitForEnter()
		}
		os.Exit(1)
	}
}

func cmdScan(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("scan", flag.ContinueOnError)
	sf := addScanFlags(fs)
	roots, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(roots) == 0 {
		return errors.New("bitte mindestens einen Ordner angeben")
	}
	_, err = doScan(ctx, roots, sf)
	return err
}

func cmdReport(args []string) error {
	fs := flag.NewFlagSet("report", flag.ContinueOnError)
	rf := addReportFlags(fs, false)
	rest, err := parse(fs, args)
	if err != nil {
		return err
	}
	path := defaultIndex
	if len(rest) > 0 {
		path = rest[0]
	}
	idx, err := index.Load(path)
	if err != nil {
		return err
	}
	return doReport(idx, rf)
}

func cmdRun(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	sf := addScanFlags(fs)
	rf := addReportFlags(fs, true)
	roots, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(roots) == 0 {
		return errors.New("bitte mindestens einen Ordner angeben")
	}
	idx, err := doScan(ctx, roots, sf)
	if err != nil {
		return err
	}
	return doReport(idx, rf)
}

func doScan(ctx context.Context, roots []string, sf scanFlags) (*index.Index, error) {
	excludes := append([]string(nil), *sf.excludes...)
	if !*sf.noDef {
		excludes = append(excludes, scan.DefaultExcludes...)
	}
	var prev *index.Index
	if !*sf.fresh {
		if p, err := index.Load(*sf.out); err == nil {
			prev = p
			fmt.Fprintf(os.Stderr, "Verwende bekannte Hashes aus %s (%d Dateien).\n", *sf.out, len(p.Files))
		}
	}
	start := time.Now()
	idx, err := scan.Run(ctx, scan.Options{
		Roots:       roots,
		Excludes:    excludes,
		WalkWorkers: *sf.walkers,
		HashWorkers: *sf.hashers,
		FullHash:    *sf.full,
		Previous:    prev,
		Progress:    os.Stderr,
		Version:     version,
	})
	if idx != nil && idx.Incomplete {
		if serr := index.Save(*sf.out, idx); serr == nil {
			fmt.Fprintf(os.Stderr, "\nAbgebrochen. Bisherige Ergebnisse sind in %s gespeichert;\nderselbe Befehl macht dort weiter.\n", *sf.out)
		}
		return nil, errors.New("Scan abgebrochen")
	}
	if err != nil {
		return nil, err
	}
	if err := index.Save(*sf.out, idx); err != nil {
		return nil, err
	}
	abs, _ := filepath.Abs(*sf.out)
	fmt.Fprintf(os.Stderr, "Fertig in %s: %d Dateien, %s gelesen, %d Fehler. Index: %s\n",
		time.Since(start).Round(time.Second), len(idx.Files), scan.FormatBytes(idx.HashedBytes), len(idx.Errors), abs)
	return idx, nil
}

func doReport(idx *index.Index, rf reportFlags) error {
	if idx.Incomplete {
		return errors.New("der Index ist unvollständig (Scan wurde abgebrochen) – bitte den Scan erneut starten")
	}
	minBytes, err := parseSize(*rf.minSize)
	if err != nil {
		return err
	}
	opt := analyze.Options{MinBytes: minBytes, MinSimilar: *rf.similar, MaxPairs: *rf.maxPairs}
	fmt.Fprintln(os.Stderr, "Vergleiche Ordner …")
	tree := analyze.Build(idx)
	groups, pairs := tree.Analyze(opt)
	data := &report.Data{
		Tree:    tree,
		Groups:  groups,
		Pairs:   pairs,
		Options: opt,
		Version: version,
	}
	out, err := os.Create(*rf.out)
	if err != nil {
		return err
	}
	if err := report.HTML(out, data); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	abs, _ := filepath.Abs(*rf.out)
	fmt.Fprintf(os.Stderr, "%d Kopie-Gruppen, %d ähnliche Paare. Bericht: %s\n", len(data.Groups), len(data.Pairs), abs)
	if *rf.csv != "" {
		c, err := os.Create(*rf.csv)
		if err != nil {
			return err
		}
		if err := report.CSV(c, data); err != nil {
			c.Close()
			return err
		}
		if err := c.Close(); err != nil {
			return err
		}
	}
	if *rf.open {
		openBrowser(abs)
	}
	return nil
}

// interactive is what a double click starts: ask for folders, then run.
func interactive(ctx context.Context) error {
	fmt.Println("twintree", version, "– doppelte und ähnliche Ordner finden")
	fmt.Println()
	fmt.Println("Welche Ordner sollen durchsucht werden? Einen Pfad pro Zeile,")
	fmt.Println(`z.B. \\truenas\daten (Windows) oder /Volumes/daten (Mac).`)
	fmt.Println("Du kannst Ordner auch ins Fenster ziehen. Leere Zeile = Start.")
	in := bufio.NewScanner(os.Stdin)
	var roots []string
	for {
		fmt.Print("> ")
		if !in.Scan() {
			break
		}
		line := cleanPath(in.Text())
		if line == "" {
			if len(roots) > 0 {
				break
			}
			continue
		}
		if st, err := os.Stat(line); err != nil || !st.IsDir() {
			fmt.Println("  Ordner nicht gefunden:", line)
			continue
		}
		roots = append(roots, line)
	}
	if len(roots) == 0 {
		return errors.New("keine Ordner angegeben")
	}
	home, _ := os.UserHomeDir()
	dir := filepath.Join(home, "twintree")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	fmt.Println("Ergebnisse kommen nach", dir)
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	sf := addScanFlags(fs)
	rf := addReportFlags(fs, true)
	*sf.out = filepath.Join(dir, defaultIndex)
	*rf.out = filepath.Join(dir, defaultReport)
	*rf.csv = filepath.Join(dir, "twintree-liste.csv")
	idx, err := doScan(ctx, roots, sf)
	if err == nil {
		err = doReport(idx, rf)
	}
	if err != nil {
		return err
	}
	waitForEnter()
	return nil
}

// cleanPath undoes what drag and drop adds: quotes, and on macOS escaped
// spaces.
func cleanPath(s string) string {
	s = strings.TrimSpace(s)
	s = strings.Trim(s, `"'`)
	if runtime.GOOS != "windows" {
		s = strings.ReplaceAll(s, `\ `, " ")
	}
	return strings.TrimSpace(s)
}

func waitForEnter() {
	fmt.Print("\nEnter drücken zum Beenden.")
	bufio.NewReader(os.Stdin).ReadString('\n')
}

func openBrowser(path string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", path)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", path)
	default:
		cmd = exec.Command("xdg-open", path)
	}
	_ = cmd.Start()
}

// parse accepts flags before and after the positional arguments.
func parse(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		args = fs.Args()
		if len(args) == 0 {
			return pos, nil
		}
		pos = append(pos, args[0])
		args = args[1:]
	}
}

// parseSize reads sizes like 500KB, 10MB or 1,5GB (base 1024).
func parseSize(s string) (int64, error) {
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

type multiFlag []string

func (m *multiFlag) String() string     { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error { *m = append(*m, v); return nil }
