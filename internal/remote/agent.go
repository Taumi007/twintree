package remote

import (
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

// These run on the NAS (twintree agent-ls / agent-shares) and print JSON.

// LocalList lists the subfolders of p. "" starts at /volume (UniFi,
// Synology) if there is one, else at the file system root.
func LocalList(p string) (*Listing, error) {
	if p == "" {
		p = "/"
		if st, err := os.Stat("/volume"); err == nil && st.IsDir() {
			p = "/volume"
		}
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

// unifiDrives are the patterns of UniFi Drive storage: one folder per drive
// with the files in .data (current firmware with a volume UUID, older
// firmware with volume1).
var unifiDrives = []string{
	"/volume/*/.srv/.unifi-drive/*/.data",
	"/volume*/.srv/.unifi-drive/*/.data",
}

// otherShares are where other NAS systems keep their shared folders.
var otherShares = []string{
	"/mnt/*/*",   // TrueNAS datasets below the pools
	"/volume1/*", // Synology
	"/share/*",   // QNAP
}

// isSharedDrive tells the UniFi folder that holds all shared drives (each
// one a subfolder of its .data) from a single personal drive.
func isSharedDrive(name string) bool {
	n := strings.ToLower(strings.ReplaceAll(name, " ", "_"))
	return n == "shared_drive" || n == "shared_drives"
}

// LocalShares finds shared folders of the NAS.
func LocalShares() []Dir { return sharesUnder("") }

// sharesUnder looks below root ("" = /), so tests can use a temp folder.
func sharesUnder(root string) []Dir {
	out := []Dir{}
	seen := map[string]bool{}
	add := func(name, p string) {
		if seen[p] || strings.HasPrefix(name, ".") || strings.HasPrefix(name, "@") || strings.HasPrefix(name, "#") ||
			name == "ix-applications" || name == "_twintree_Papierkorb" {
			return
		}
		if st, err := os.Stat(p); err != nil || !st.IsDir() {
			return
		}
		seen[p] = true
		out = append(out, Dir{Name: name, Path: p})
	}
	for _, g := range unifiDrives {
		matches, _ := filepath.Glob(root + g)
		for _, m := range matches {
			drive := path.Base(path.Dir(m))
			if !isSharedDrive(drive) {
				add(drive, m)
				continue
			}
			// The shared drives are the folders inside Shared_Drive/.data.
			es, _ := os.ReadDir(m)
			for _, e := range es {
				if e.IsDir() {
					add(e.Name(), path.Join(m, e.Name()))
				}
			}
		}
	}
	if len(out) > 0 {
		return out // a UNAS: the other patterns would only add system folders
	}
	for _, g := range otherShares {
		matches, _ := filepath.Glob(root + g)
		for _, m := range matches {
			add(path.Base(m), m)
		}
	}
	return out
}

// ShareOf splits a folder on the NAS into the name of the share it is in
// and the path inside that share, as a computer sees it over SMB.
func ShareOf(nasPath string) (share string, sub []string) {
	parts := strings.Split(strings.Trim(nasPath, "/"), "/")
	for i, p := range parts {
		if p != ".unifi-drive" || i+2 >= len(parts) || parts[i+2] != ".data" {
			continue
		}
		drive, rest := parts[i+1], parts[i+3:]
		if isSharedDrive(drive) && len(rest) > 0 {
			return rest[0], rest[1:]
		}
		return drive, rest
	}
	return path.Base(nasPath), nil
}
