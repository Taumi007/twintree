//go:build embedremote

package remote

import _ "embed"

// Built by the release workflow before the desktop builds.
var (
	//go:embed bin/twintree-linux-arm64.gz
	linuxARM64 []byte
	//go:embed bin/twintree-linux-amd64.gz
	linuxAMD64 []byte
)

func init() {
	embedded = map[string][]byte{"arm64": linuxARM64, "amd64": linuxAMD64}
}
