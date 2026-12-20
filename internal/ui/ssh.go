package ui

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/taumi007/twintree/internal/analyze"
	"github.com/taumi007/twintree/internal/index"
	"github.com/taumi007/twintree/internal/remote"
	"github.com/taumi007/twintree/internal/scan"
)

// connect opens SSH with the saved settings and the password in memory and
// makes sure the program is on the NAS.
func (a *App) connect(ctx context.Context) (*remote.Client, *remote.Agent, error) {
	a.mu.Lock()
	cfg := a.settings.SSH
	cfg.Password = a.password
	known := remote.KnownHosts{}
	for k, v := range a.known {
		known[k] = v
	}
	a.mu.Unlock()
	if cfg.Password == "" && cfg.KeyFile == "" {
		return nil, nil, errors.New("bitte unter „Start“ das SSH-Passwort eingeben und verbinden")
	}
	c, err := remote.Dial(ctx, cfg, known)
	if err != nil {
		var uh *remote.UnknownHostError
		if errors.As(err, &uh) {
			a.mu.Lock()
			a.pendingFP = uh.Addr + " " + uh.Fingerprint
			a.mu.Unlock()
		}
		return nil, nil, err
	}
	ag, err := remote.EnsureAgent(c)
	if err != nil {
		c.Close()
		return nil, nil, err
	}
	return c, ag, nil
}

type connectResult struct {
	OK          bool         `json:"ok"`
	NeedsTrust  bool         `json:"needs_trust,omitempty"`
	Changed     bool         `json:"changed,omitempty"`
	Fingerprint string       `json:"fingerprint,omitempty"`
	Shares      []remote.Dir `json:"shares,omitempty"`
}

// sshConnect is the "Verbinden" button: remember the password for this
// session, connect, upload the program and list the shares.
func (a *App) sshConnect(ctx context.Context, password string) (any, error) {
	a.mu.Lock()
	if password != "" {
		a.password = password
	}
	a.mu.Unlock()
	c, ag, err := a.connect(ctx)
	if err != nil {
		var uh *remote.UnknownHostError
		if errors.As(err, &uh) {
			return connectResult{NeedsTrust: true, Changed: uh.Changed, Fingerprint: uh.Fingerprint}, nil
		}
		return nil, err
	}
	defer c.Close()
	shares, err := ag.Shares()
	if err != nil {
		return nil, fmt.Errorf("Freigaben nicht gefunden: %w", err)
	}
	return connectResult{OK: true, Shares: shares}, nil
}

// sshTrust stores the fingerprint the user just confirmed.
func (a *App) sshTrust(fp string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	addr, pending, ok := strings.Cut(a.pendingFP, " ")
	if !ok || pending != fp {
		return errors.New("Fingerabdruck passt nicht zur Verbindung – bitte erneut verbinden")
	}
	a.known[addr] = fp
	a.pendingFP = ""
	return writeJSON(a.path("ssh_known_hosts.json"), a.known)
}

func (a *App) sshBrowse(ctx context.Context, p string) (any, error) {
	c, ag, err := a.connect(ctx)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	return ag.List(p)
}

// SuggestLocal guesses where this computer reaches a NAS folder over SMB
// (\\host\share\sub on Windows, /Volumes/share/sub on a Mac).
func SuggestLocal(host, nasPath string) string {
	share, sub := remote.ShareOf(nasPath)
	switch runtime.GOOS {
	case "windows":
		return strings.Join(append([]string{`\\` + host, share}, sub...), `\`)
	case "darwin":
		p := path.Join(append([]string{"/Volumes", share}, sub...)...)
		if _, err := os.Stat(path.Join("/Volumes", share)); err == nil {
			return p
		}
		return ""
	}
	return ""
}

// runRemoteScan scans on the NAS and maps its paths to local ones.
func (a *App) runRemoteScan(ctx context.Context, j *job, st Settings) error {
	var roots []string
	for _, r := range st.RemoteRoots {
		roots = append(roots, r.NAS)
	}
	if len(roots) == 0 {
		return errors.New("bitte zuerst mindestens einen Ordner auf der NAS hinzufügen")
	}
	a.setProgress(j, "Verbinde mit der NAS …")
	c, ag, err := a.connect(ctx)
	if err != nil {
		return err
	}
	defer c.Close()

	sum := sha256.Sum256([]byte(strings.Join(roots, "\n")))
	start := time.Now()
	data, err := ag.Scan(ctx, remote.ScanOptions{
		Roots: roots, Workers: st.Workers, Walkers: st.Walkers,
		Excludes: st.Excludes, NoDefaultExcl: !st.UseDefaultExcludes,
		IndexName:  "index-" + hex.EncodeToString(sum[:6]) + ".json.gz",
		OnProgress: func(l string) { a.setProgress(j, "NAS: "+l) },
	})
	if err != nil {
		return err
	}
	idx, err := index.Read(bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("Index von der NAS: %w", err)
	}
	idx.Remote = st.SSH.Host
	idx.RemoteRoots = append([]string(nil), idx.Roots...)
	a.setProgress(j, "Prüfe die Zuordnung zu den Netzwerkpfaden …")
	warnings := mapRoots(idx, st.RemoteRoots)
	if err := index.Save(a.path("index.json.gz"), idx); err != nil {
		return err
	}
	a.mu.Lock()
	a.idx = idx
	a.analyze()
	a.lastMsg = "Scan auf der NAS fertig in " + time.Since(start).Round(time.Second).String() + ": " +
		itoa(len(idx.Files)) + " Dateien, dort " + scan.FormatBytes(idx.HashedBytes) + " gelesen, " +
		scan.FormatBytes(int64(len(data))) + " übertragen."
	if len(warnings) > 0 {
		a.lastMsg += " " + strings.Join(warnings, " ")
	}
	a.mu.Unlock()
	return nil
}

// mapRoots sets idx.Roots to the local paths the user gave and checks a
// few files through them. It returns warnings for the user.
func mapRoots(idx *index.Index, rr []RemoteRoot) []string {
	local := map[string]string{}
	for _, r := range rr {
		local[r.NAS] = strings.TrimSpace(r.Local)
	}
	var warn []string
	idx.Roots = append([]string(nil), idx.RemoteRoots...)
	for i, nas := range idx.RemoteRoots {
		l := local[nas]
		if l == "" {
			continue
		}
		if msg := checkMapping(idx, i, l); msg != "" {
			warn = append(warn, msg)
			continue
		}
		idx.Roots[i] = l
	}
	return warn
}

// checkMapping looks at up to 5 files of root i under the local path.
func checkMapping(idx *index.Index, root int, local string) string {
	if st, err := os.Stat(local); err != nil || !st.IsDir() {
		return "Der Netzwerkpfad " + local + " ist gerade nicht erreichbar – Aufräumen dort erst, wenn er verbunden ist."
	}
	checked := 0
	for k := range idx.Files {
		f := &idx.Files[k]
		if f.Root != root || f.Size == 0 {
			continue
		}
		st, err := os.Stat(filepath.Join(local, filepath.FromSlash(f.Path)))
		if err != nil || st.Size() != f.Size {
			return "Unter " + local + " liegen andere Dateien als auf der NAS (z. B. fehlt " + f.Path +
				") – bitte den Netzwerkpfad prüfen."
		}
		if checked++; checked >= 5 {
			break
		}
	}
	return ""
}

// remap applies changed local paths to the current index without a new
// scan. Caller holds a.mu.
func (a *App) remap() []string {
	if a.idx == nil || a.idx.Remote == "" {
		return nil
	}
	next := *a.idx
	warn := mapRoots(&next, a.settings.RemoteRoots)
	a.migrateDecisions(a.idx.Roots, next.Roots)
	a.idx = &next
	_ = index.Save(a.path("index.json.gz"), a.idx)
	a.analyze()
	return warn
}

// migrateDecisions rewrites the paths in the user's choices when the roots
// they lie in get another spelling (NAS path -> network path), so no choice
// is lost. Caller holds a.mu.
func (a *App) migrateDecisions(oldRoots, newRoots []string) {
	move := func(p string) string {
		for i, old := range oldRoots {
			if i < len(newRoots) && old != newRoots[i] {
				if rel, ok := analyze.SplitDisplay(old, p); ok {
					return analyze.JoinDisplay(newRoots[i], rel)
				}
			}
		}
		return p
	}
	lines := func(k string) string {
		parts := strings.Split(k, "\n")
		for i := range parts {
			parts[i] = move(parts[i])
		}
		sort.Strings(parts)
		return strings.Join(parts, "\n")
	}
	groups := map[string]string{}
	for k, v := range a.decisions.Groups {
		groups[lines(k)] = move(v)
	}
	pairs := map[string]string{}
	for k, v := range a.decisions.Pairs {
		// The order of A and B in a pair key is kept, not sorted.
		parts := strings.Split(k, "\n")
		for i := range parts {
			parts[i] = move(parts[i])
		}
		pairs[strings.Join(parts, "\n")] = v
	}
	a.decisions.Groups, a.decisions.Pairs = groups, pairs
	_ = writeJSON(a.path("auswahl.json"), a.decisions)
}

// unmapped reports whether root r of a NAS scan has no local path, so its
// folders cannot be moved from here.
func (a *App) unmapped(r int) bool {
	return a.idx != nil && a.idx.Remote != "" && r < len(a.idx.RemoteRoots) && a.idx.Roots[r] == a.idx.RemoteRoots[r]
}
