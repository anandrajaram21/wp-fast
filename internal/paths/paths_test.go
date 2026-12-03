package paths

import (
	"os"
	"testing"
)

func TestEnsureCreatesPrivateDirs(t *testing.T) {
	p := Paths{Home: t.TempDir()}
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{p.CADir(), p.CertsDir(), p.Run(), p.Locks()} {
		info, err := os.Stat(d)
		if err != nil {
			t.Fatalf("stat %s: %v", d, err)
		}
		if info.Mode().Perm() != 0o700 {
			t.Errorf("%s mode = %o, want 0700", d, info.Mode().Perm())
		}
	}
}
