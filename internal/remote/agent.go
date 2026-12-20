package remote

import (
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

// These run on the NAS (twintree agent-ls / agent-shares) and print JSON.

// LocalList lists the subfolders of p ("" or "/" = the file system root).
func LocalList(p string) (*Listing, error) {
	if p == "" {
		p = "/"
	}
	p = path.Clean(p)
	es, err := os.ReadDir(p)
	if err != nil {
		return nil, err
	}
	l := &Listing{Path: p, Dirs: []Dir{}}
	if p != "/" {
		l.Parent = path.Dir(p)
	}
	for _, e := range es {
		if !e.IsDir() || e.Name() == "_twintree_Papierkorb" {
			continue
		}
		l.Dirs = append(l.Dirs, Dir{Name: e.Name(), Path: path.Join(p, e.Name())})
	}
	sort.Slice(l.Dirs, func(i, j int) bool { return strings.ToLower(l.Dirs[i].Name) < strings.ToLower(l.Dirs[j].Name) })
	return l, nil
}

// sharePatterns are where NAS systems keep their shared folders. name
// picks the share name from a match.
var sharePatterns = []struct {
	glob string
	name func(string) string
}{
	// UniFi UNAS: one folder per drive, files in .data (current firmware
	// with a volume UUID, older firmware with volume1).
	{"/volume/*/.srv/.unifi-drive/*/.data", func(p string) string { return path.Base(path.Dir(p)) }},
	{"/volume1/.srv/.unifi-drive/*/.data", func(p string) string { return path.Base(path.Dir(p)) }},
	// TrueNAS: datasets below the pools.
	{"/mnt/*/*", path.Base},
	// Synology and similar.
	{"/volume1/*", path.Base},
	{"/share/*", path.Base},
}

// LocalShares finds shared folders of the NAS.
func LocalShares() []Dir {
	out := []Dir{}
	seen := map[string]bool{}
	for _, sp := range sharePatterns {
		matches, _ := filepath.Glob(sp.glob)
		for _, m := range matches {
			name := sp.name(m)
			if strings.HasPrefix(name, ".") || strings.HasPrefix(name, "@") || strings.HasPrefix(name, "#") ||
				name == "ix-applications" || seen[m] {
				continue
			}
			if st, err := os.Stat(m); err != nil || !st.IsDir() {
				continue
			}
			seen[m] = true
			out = append(out, Dir{Name: name, Path: m})
		}
		if len(out) > 0 && strings.Contains(sp.glob, "unifi-drive") {
			break // a UNAS: the other patterns would only add system folders
		}
	}
	return out
}
