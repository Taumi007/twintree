package remote

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// embedded is filled by binary_embed.go in release builds: the gzipped
// Linux builds for the NAS, keyed by GOARCH.
var embedded map[string][]byte

// Binary returns the Linux build of twintree for arch (arm64 or amd64).
// Release builds carry both; a development build looks for
// twintree-linux-<arch> next to itself or in the current folder.
func Binary(arch string) ([]byte, error) {
	if gz, ok := embedded[arch]; ok {
		zr, err := gzip.NewReader(bytes.NewReader(gz))
		if err != nil {
			return nil, err
		}
		return io.ReadAll(zr)
	}
	name := "twintree-linux-" + arch
	var dirs []string
	if exe, err := os.Executable(); err == nil {
		dirs = append(dirs, filepath.Dir(exe))
	}
	dirs = append(dirs, ".")
	for _, d := range dirs {
		if b, err := os.ReadFile(filepath.Join(d, name)); err == nil {
			return b, nil
		}
	}
	return nil, fmt.Errorf("für den SSH-Modus fehlt die Datei %s – bitte die Version von der GitHub-Release-Seite verwenden", name)
}
