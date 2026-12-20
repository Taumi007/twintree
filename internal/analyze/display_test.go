package analyze

import "testing"

func TestJoinSplitDisplay(t *testing.T) {
	for _, c := range []struct{ root, rel, want string }{
		{`\\unas\Daten`, "Fotos/2019", `\\unas\Daten\Fotos\2019`},
		{`\\unas\Daten\`, "a", `\\unas\Daten\a`},
		{"/Volumes/Daten", "Fotos/2019", "/Volumes/Daten/Fotos/2019"},
		{"/Volumes/Daten/", "a", "/Volumes/Daten/a"},
	} {
		got := JoinDisplay(c.root, c.rel)
		if got != c.want {
			t.Errorf("JoinDisplay(%q, %q) = %q", c.root, c.rel, got)
		}
		if rel, ok := SplitDisplay(c.root, got); !ok || rel != c.rel {
			t.Errorf("SplitDisplay(%q, %q) = %q, %v", c.root, got, rel, ok)
		}
	}
	if _, ok := SplitDisplay("/Volumes/Daten", "/Volumes/Daten2/x"); ok {
		t.Error("prefix of another folder matched")
	}
}
