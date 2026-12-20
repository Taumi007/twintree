package remote

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestSharesUnderUnifiSharedDrive(t *testing.T) {
	root := t.TempDir()
	mk := func(p string) {
		if err := os.MkdirAll(filepath.Join(root, p), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	base := "/volume/a6c85a77/.srv/.unifi-drive"
	mk(base + "/Shared_Drive/.data/Antonio/Fotos")
	mk(base + "/Shared_Drive/.data/Buero")
	mk(base + "/Shared_Drive/.data/.hidden")
	mk(base + "/max/.data/Dokumente")
	got := sharesUnder(root)
	names := map[string]string{}
	for _, d := range got {
		names[d.Name] = d.Path
	}
	want := map[string]string{
		"Antonio": root + base + "/Shared_Drive/.data/Antonio",
		"Buero":   root + base + "/Shared_Drive/.data/Buero",
		"max":     root + base + "/max/.data",
	}
	if !reflect.DeepEqual(names, want) {
		t.Fatalf("got %v, want %v", names, want)
	}
}

func TestShareOf(t *testing.T) {
	for _, c := range []struct {
		in    string
		share string
		sub   []string
	}{
		{"/volume/a6c8/.srv/.unifi-drive/Shared_Drive/.data/Antonio", "Antonio", []string{}},
		{"/volume/a6c8/.srv/.unifi-drive/Shared_Drive/.data/Antonio/Fotos/2020", "Antonio", []string{"Fotos", "2020"}},
		{"/volume/a6c8/.srv/.unifi-drive/max/.data", "max", []string{}},
		{"/volume/a6c8/.srv/.unifi-drive/max/.data/Docs", "max", []string{"Docs"}},
		{"/mnt/tank/Daten", "Daten", nil},
	} {
		share, sub := ShareOf(c.in)
		if share != c.share || len(sub) != len(c.sub) || (len(sub) > 0 && !reflect.DeepEqual(sub, c.sub)) {
			t.Errorf("ShareOf(%q) = %q %v, want %q %v", c.in, share, sub, c.share, c.sub)
		}
	}
}
