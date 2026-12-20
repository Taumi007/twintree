// Package report renders the analysis as a self-contained HTML page and as
// CSV, both in German.
package report

import (
	"embed"
	"encoding/csv"
	"fmt"
	"html/template"
	"io"
	"strconv"
	"strings"

	"github.com/taumi007/twintree/internal/analyze"
	"github.com/taumi007/twintree/internal/scan"
)

//go:embed report.html.tmpl
var files embed.FS

// maxListed limits file lists per comparison so the page stays usable.
const maxListed = 300

// Data is everything the report shows.
type Data struct {
	Tree    *analyze.Tree
	Groups  []analyze.Group
	Pairs   []analyze.Pair
	Options analyze.Options
	Version string
}

type viewFolder struct {
	Path string
}

type viewGroup struct {
	Kind        string
	Hint        string
	Folders     []viewFolder
	Count       int
	Size        string
	Reclaimable string
}

type viewList struct {
	Title string
	Items []string
	More  int
}

type viewPair struct {
	A, B       string
	Similarity string
	Shared     string
	SizeA      string
	SizeB      string
	CountA     int
	CountB     int
	Verdict    string
	Lists      []viewList
	Same       int
}

type view struct {
	Version        string
	Created        string
	Host           string
	Roots          []string
	Files          int
	Folders        int
	Total          string
	Hashed         string
	MinSize        string
	MinSimilar     string
	Errors         []string
	MoreErrors     int
	Groups         []viewGroup
	Identical      int
	SameContent    int
	Reclaimable    string
	Pairs          []viewPair
	PairsTruncated bool
}

// HTML writes the report page.
func HTML(w io.Writer, d *Data) error {
	tmpl, err := template.ParseFS(files, "report.html.tmpl")
	if err != nil {
		return err
	}
	return tmpl.Execute(w, build(d))
}

func build(d *Data) view {
	t := d.Tree
	idx := t.Idx
	v := view{
		Version:    d.Version,
		Created:    idx.Created.Local().Format("02.01.2006 15:04"),
		Host:       idx.Host,
		Roots:      idx.Roots,
		Files:      len(idx.Files),
		Folders:    len(t.Dirs),
		Hashed:     scan.FormatBytes(idx.HashedBytes),
		MinSize:    scan.FormatBytes(d.Options.MinBytes),
		MinSimilar: fmt.Sprintf("%.0f %%", d.Options.MinSimilar*100),
	}
	var total, reclaim int64
	for i := range idx.Files {
		total += idx.Files[i].Size
	}
	v.Total = scan.FormatBytes(total)
	v.Errors = idx.Errors
	if len(v.Errors) > 50 {
		v.MoreErrors = len(v.Errors) - 50
		v.Errors = v.Errors[:50]
	}
	for _, g := range d.Groups {
		vg := viewGroup{
			Count:       g.Count,
			Size:        scan.FormatBytes(g.Bytes),
			Reclaimable: scan.FormatBytes(g.Reclaimable()),
		}
		if g.Kind == analyze.Identical {
			vg.Kind = "identisch"
			vg.Hint = "Gleiche Namen, gleiche Struktur, gleicher Inhalt."
			v.Identical++
		} else {
			vg.Kind = "gleicher Inhalt"
			vg.Hint = "Dieselben Dateien, aber umbenannt oder anders einsortiert."
			v.SameContent++
		}
		for _, dir := range g.Dirs {
			vg.Folders = append(vg.Folders, viewFolder{Path: t.Display(dir)})
		}
		reclaim += g.Reclaimable()
		v.Groups = append(v.Groups, vg)
	}
	v.Reclaimable = scan.FormatBytes(reclaim)
	v.PairsTruncated = d.Options.MaxPairs > 0 && len(d.Pairs) >= d.Options.MaxPairs
	for _, p := range d.Pairs {
		v.Pairs = append(v.Pairs, pairView(t, p))
	}
	return v
}

func pairView(t *analyze.Tree, p analyze.Pair) viewPair {
	da, db := t.Dirs[p.A], t.Dirs[p.B]
	diff := t.Compare(p.A, p.B)
	vp := viewPair{
		A:          t.Display(p.A),
		B:          t.Display(p.B),
		Similarity: fmt.Sprintf("%.0f %%", p.Similarity*100),
		Shared:     scan.FormatBytes(p.Shared),
		SizeA:      scan.FormatBytes(da.Bytes),
		SizeB:      scan.FormatBytes(db.Bytes),
		CountA:     da.Count,
		CountB:     db.Count,
		Same:       len(diff.Same),
	}
	switch {
	case diff.BContainsA() && diff.AContainsB():
		vp.Verdict = "Gleicher Inhalt, nur anders angeordnet."
	case diff.BContainsA():
		vp.Verdict = "B enthält alles aus A (und mehr) – A ist vermutlich der ältere Stand."
	case diff.AContainsB():
		vp.Verdict = "A enthält alles aus B (und mehr) – B ist vermutlich der ältere Stand."
	case len(diff.Changed) > 0:
		vp.Verdict = fmt.Sprintf("Beide Seiten haben eigene Änderungen (%d Dateien mit gleichem Namen, aber anderem Inhalt) – vor dem Löschen zusammenführen.", len(diff.Changed))
	default:
		vp.Verdict = "Beide Seiten haben eigene Dateien – vor dem Löschen zusammenführen."
	}
	vp.Lists = []viewList{
		list(fmt.Sprintf("Gleicher Name, anderer Inhalt (%d)", len(diff.Changed)), diff.Changed),
		list(fmt.Sprintf("Nur in A (%d, %s)", len(diff.OnlyA), scan.FormatBytes(diff.BytesA)), diff.OnlyA),
		list(fmt.Sprintf("Nur in B (%d, %s)", len(diff.OnlyB), scan.FormatBytes(diff.BytesB)), diff.OnlyB),
	}
	moved := make([]string, len(diff.Moved))
	for i, m := range diff.Moved {
		moved[i] = m.A + "  →  " + m.B
	}
	vp.Lists = append(vp.Lists, list(fmt.Sprintf("Verschoben/umbenannt (%d)", len(moved)), moved))
	return vp
}

func list(title string, items []string) viewList {
	l := viewList{Title: title, Items: items}
	if len(items) > maxListed {
		l.Items = items[:maxListed]
		l.More = len(items) - maxListed
	}
	return l
}

// CSV writes one row per folder of each duplicate group and per similar
// pair, for spreadsheets (semicolon separated, as German Excel expects).
func CSV(w io.Writer, d *Data) error {
	// UTF-8 BOM so Excel shows umlauts correctly.
	if _, err := io.WriteString(w, "\ufeff"); err != nil {
		return err
	}
	cw := csv.NewWriter(w)
	cw.Comma = ';'
	cw.Write([]string{"Gruppe", "Art", "Ordner", "Dateien", "Bytes", "Ähnlichkeit", "Vergleich mit"})
	for i, g := range d.Groups {
		kind := "identisch"
		if g.Kind == analyze.SameContent {
			kind = "gleicher Inhalt"
		}
		for _, dir := range g.Dirs {
			cw.Write([]string{
				"D" + strconv.Itoa(i+1), kind, d.Tree.Display(dir),
				strconv.Itoa(g.Count), strconv.FormatInt(g.Bytes, 10), "100", "",
			})
		}
	}
	for i, p := range d.Pairs {
		a, b := d.Tree.Dirs[p.A], d.Tree.Dirs[p.B]
		sim := strings.Replace(fmt.Sprintf("%.1f", p.Similarity*100), ".", ",", 1)
		cw.Write([]string{"S" + strconv.Itoa(i+1), "ähnlich", d.Tree.Display(p.A),
			strconv.Itoa(a.Count), strconv.FormatInt(a.Bytes, 10), sim, d.Tree.Display(p.B)})
		cw.Write([]string{"S" + strconv.Itoa(i+1), "ähnlich", d.Tree.Display(p.B),
			strconv.Itoa(b.Count), strconv.FormatInt(b.Bytes, 10), sim, d.Tree.Display(p.A)})
	}
	cw.Flush()
	return cw.Error()
}
