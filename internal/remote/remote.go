// Package remote runs twintree on the NAS over SSH: it uploads the Linux
// build of the program, lets it scan the disks locally and downloads only
// the finished index. File contents never cross the network.
package remote

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

// Config says how to reach the NAS. The password is never stored.
type Config struct {
	Host     string `json:"host"`
	Port     int    `json:"port"`
	User     string `json:"user"`
	KeyFile  string `json:"key_file"`
	Password string `json:"-"`
}

func (c Config) addr() string {
	port := c.Port
	if port == 0 {
		port = 22
	}
	return net.JoinHostPort(c.Host, strconv.Itoa(port))
}

// UnknownHostError is returned on the first connection to a NAS (or when
// its key changed): the user has to confirm the fingerprint.
type UnknownHostError struct {
	Addr        string
	Fingerprint string
	Changed     bool // a different key was trusted before
}

func (e *UnknownHostError) Error() string {
	if e.Changed {
		return "ACHTUNG: Die NAS meldet sich mit einem anderen Schlüssel als bisher (" + e.Fingerprint +
			"). Das passiert nach einer Neuinstallation – oder wenn sich jemand dazwischenschaltet."
	}
	return "Unbekannte NAS, Fingerabdruck " + e.Fingerprint
}

// KnownHosts maps host:port to the trusted key fingerprint (SHA256:…).
type KnownHosts map[string]string

// Client is an open SSH connection.
type Client struct {
	ssh *ssh.Client
}

// Dial connects and checks the host key against known.
func Dial(ctx context.Context, cfg Config, known KnownHosts) (*Client, error) {
	if strings.TrimSpace(cfg.Host) == "" {
		return nil, errors.New("bitte die Adresse der NAS eingeben")
	}
	user := cfg.User
	if user == "" {
		user = "root"
	}
	var auth []ssh.AuthMethod
	if cfg.KeyFile != "" {
		key, err := os.ReadFile(expandHome(cfg.KeyFile))
		if err != nil {
			return nil, fmt.Errorf("Schlüsseldatei: %w", err)
		}
		signer, err := ssh.ParsePrivateKey(key)
		if err != nil {
			var pp *ssh.PassphraseMissingError
			if errors.As(err, &pp) && cfg.Password != "" {
				signer, err = ssh.ParsePrivateKeyWithPassphrase(key, []byte(cfg.Password))
			}
			if err != nil {
				return nil, fmt.Errorf("Schlüsseldatei: %w", err)
			}
		}
		auth = append(auth, ssh.PublicKeys(signer))
	}
	if cfg.Password != "" {
		auth = append(auth, ssh.Password(cfg.Password),
			ssh.KeyboardInteractive(func(_, _ string, qs []string, _ []bool) ([]string, error) {
				ans := make([]string, len(qs))
				for i := range ans {
					ans[i] = cfg.Password
				}
				return ans, nil
			}))
	}
	if len(auth) == 0 {
		return nil, errors.New("bitte Passwort oder Schlüsseldatei angeben")
	}
	addr := cfg.addr()
	conf := &ssh.ClientConfig{
		User: user,
		Auth: auth,
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			fp := ssh.FingerprintSHA256(key)
			switch known[addr] {
			case fp:
				return nil
			case "":
				return &UnknownHostError{Addr: addr, Fingerprint: fp}
			default:
				return &UnknownHostError{Addr: addr, Fingerprint: fp, Changed: true}
			}
		},
		Timeout: 15 * time.Second,
	}
	d := net.Dialer{Timeout: 15 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("NAS nicht erreichbar (%s): %w", addr, err)
	}
	c, chans, reqs, err := ssh.NewClientConn(conn, addr, conf)
	if err != nil {
		conn.Close()
		var uh *UnknownHostError
		if errors.As(err, &uh) {
			return nil, uh
		}
		if strings.Contains(err.Error(), "unable to authenticate") {
			return nil, errors.New("Anmeldung fehlgeschlagen – Benutzer oder Passwort falsch?")
		}
		return nil, fmt.Errorf("SSH: %w", err)
	}
	return &Client{ssh: ssh.NewClient(c, chans, reqs)}, nil
}

// Close ends the connection.
func (c *Client) Close() error { return c.ssh.Close() }

// Run executes a command and returns its standard output.
func (c *Client) Run(cmd string, stdin io.Reader) ([]byte, error) {
	s, err := c.ssh.NewSession()
	if err != nil {
		return nil, err
	}
	defer s.Close()
	var out, errb bytes.Buffer
	s.Stdout, s.Stderr, s.Stdin = &out, &errb, stdin
	if err := s.Run(cmd); err != nil {
		msg := strings.TrimSpace(errb.String())
		if msg == "" {
			msg = err.Error()
		}
		return out.Bytes(), errors.New(msg)
	}
	return out.Bytes(), nil
}

// Quote makes s a single shell word.
func Quote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func expandHome(p string) string {
	if strings.HasPrefix(p, "~") {
		if home, err := os.UserHomeDir(); err == nil {
			return home + p[1:]
		}
	}
	return p
}

// Agent is the uploaded program on the NAS.
type Agent struct {
	c    *Client
	Path string
	Dir  string
}

// EnsureAgent uploads the Linux build matching the NAS, unless the same
// build is already there (kept in ~/.twintree for the next run).
func EnsureAgent(c *Client) (*Agent, error) {
	out, err := c.Run("uname -m; echo $HOME", nil)
	if err != nil {
		return nil, fmt.Errorf("NAS-System nicht erkannt: %w", err)
	}
	lines := strings.Fields(string(out))
	if len(lines) < 2 {
		return nil, errors.New("NAS-System nicht erkannt")
	}
	arch := map[string]string{"aarch64": "arm64", "arm64": "arm64", "x86_64": "amd64", "amd64": "amd64"}[lines[0]]
	if arch == "" {
		return nil, fmt.Errorf("Prozessor der NAS (%s) wird nicht unterstützt", lines[0])
	}
	bin, err := Binary(arch)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(bin)
	dir := path.Join(lines[1], ".twintree")
	p := path.Join(dir, "twintree-"+hex.EncodeToString(sum[:6]))
	a := &Agent{c: c, Path: p, Dir: dir}
	if _, err := c.Run("test -x "+Quote(p), nil); err == nil {
		return a, nil
	}
	tmp := p + ".tmp"
	cmd := "mkdir -p " + Quote(dir) + " && rm -f " + Quote(dir) + "/twintree-* && cat > " + Quote(tmp) +
		" && chmod 755 " + Quote(tmp) + " && mv " + Quote(tmp) + " " + Quote(p)
	if _, err := c.Run(cmd, bytes.NewReader(bin)); err != nil {
		return nil, fmt.Errorf("Programm konnte nicht auf die NAS kopiert werden: %w", err)
	}
	if _, err := c.Run(Quote(p)+" version", nil); err != nil {
		return nil, fmt.Errorf("Programm startet auf der NAS nicht: %w", err)
	}
	return a, nil
}

// Dir is one folder on the NAS.
type Dir struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

// Listing is a folder and its subfolders.
type Listing struct {
	Path   string `json:"path"`
	Parent string `json:"parent"`
	Dirs   []Dir  `json:"dirs"`
}

// List lists subfolders of p on the NAS.
func (a *Agent) List(p string) (*Listing, error) {
	out, err := a.c.Run(Quote(a.Path)+" agent-ls "+Quote(p), nil)
	if err != nil {
		return nil, err
	}
	var l Listing
	return &l, json.Unmarshal(out, &l)
}

// Shares finds the shared folders of the NAS (UniFi, TrueNAS, Synology …).
func (a *Agent) Shares() ([]Dir, error) {
	out, err := a.c.Run(Quote(a.Path)+" agent-shares", nil)
	if err != nil {
		return nil, err
	}
	var d []Dir
	return d, json.Unmarshal(out, &d)
}

// ScanOptions are passed to "twintree scan" on the NAS.
type ScanOptions struct {
	Roots         []string
	Workers       int
	Walkers       int
	Excludes      []string
	NoDefaultExcl bool
	IndexName     string // file in the agent's folder; reused as cache
	OnProgress    func(line string)
}

// Scan runs the scan on the NAS and returns the gzip index it wrote. On
// cancel the NAS keeps its partial index and the next scan resumes there.
func (a *Agent) Scan(ctx context.Context, o ScanOptions) ([]byte, error) {
	idx := path.Join(a.Dir, o.IndexName)
	args := []string{Quote(a.Path), "scan", "-o", Quote(idx),
		"-workers", strconv.Itoa(o.Workers), "-walkers", strconv.Itoa(o.Walkers)}
	if o.NoDefaultExcl {
		args = append(args, "-no-default-excludes")
	}
	for _, e := range o.Excludes {
		args = append(args, "-exclude", Quote(e))
	}
	for _, r := range o.Roots {
		args = append(args, Quote(r))
	}
	// "echo $$; exec" makes the first output line the scanner's own pid.
	cmd := "echo $$; exec " + strings.Join(args, " ")

	s, err := a.c.ssh.NewSession()
	if err != nil {
		return nil, err
	}
	defer s.Close()
	stdout, _ := s.StdoutPipe()
	stderr, _ := s.StderrPipe()
	if err := s.Start(cmd); err != nil {
		return nil, err
	}
	pid := make(chan string, 1)
	go func() {
		line, _ := bufio.NewReader(stdout).ReadString('\n')
		pid <- strings.TrimSpace(line)
		io.Copy(io.Discard, stdout)
	}()
	var last string
	var mu sync.Mutex
	done := make(chan struct{})
	go func() {
		defer close(done)
		sc := bufio.NewScanner(stderr)
		sc.Split(splitLines)
		for sc.Scan() {
			l := strings.TrimSpace(sc.Text())
			if l == "" {
				continue
			}
			mu.Lock()
			last = l
			mu.Unlock()
			if o.OnProgress != nil {
				o.OnProgress(l)
			}
		}
	}()
	wait := make(chan error, 1)
	go func() { wait <- s.Wait() }()
	select {
	case err = <-wait:
	case <-ctx.Done():
		// Ctrl+C for the scanner on the NAS: it saves what it has.
		if p := <-pid; p != "" {
			_, _ = a.c.Run("kill -INT "+Quote(p), nil)
		}
		<-wait
		<-done
		return nil, errors.New("Scan abgebrochen. Der bisherige Stand bleibt auf der NAS, ein neuer Scan macht dort weiter")
	}
	<-done
	if err != nil {
		mu.Lock()
		defer mu.Unlock()
		if last != "" {
			return nil, fmt.Errorf("Scan auf der NAS fehlgeschlagen: %s", last)
		}
		return nil, fmt.Errorf("Scan auf der NAS fehlgeschlagen: %w", err)
	}
	if o.OnProgress != nil {
		o.OnProgress("Lade Index von der NAS …")
	}
	return a.c.Run("cat "+Quote(idx), nil)
}

// splitLines splits on \n and on the \r the progress line uses.
func splitLines(data []byte, atEOF bool) (int, []byte, error) {
	if i := bytes.IndexAny(data, "\r\n"); i >= 0 {
		return i + 1, data[:i], nil
	}
	if atEOF && len(data) > 0 {
		return len(data), data, nil
	}
	return 0, nil, nil
}
