package execenv

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

type subscriptionFixture struct {
	project, runtimePath string
	versions             [2]struct {
		root, scriptDigest string
	}
}

func newSubscriptionFixture(t *testing.T) subscriptionFixture {
	t.Helper()
	base := t.TempDir()
	f := subscriptionFixture{
		project: filepath.Join(base, "Business Project"),
		// Pass an explicit missing binary to adapters to prevent PATH lookup.
		runtimePath: filepath.Join(base, "missing runtime", "agent"),
	}
	if err := os.Mkdir(f.project, 0o700); err != nil {
		t.Fatal(err)
	}
	for i, label := range []string{"A", "B"} {
		version := &f.versions[i]
		version.root = filepath.Join(base, "Renamed Skill "+label)
		script := "print('" + label + "')\n"
		sum := sha256.Sum256([]byte(script))
		version.scriptDigest = hex.EncodeToString(sum[:])
		for path, content := range map[string]string{
			"SKILL.md":              "---\nname: sample\ndescription: Read local resources.\n---\nRun scripts/read.py.\n",
			"scripts/read.py":       script,
			"scripts/lib/input.txt": "sample input\n",
			"templates/spec.md":     "# Sample\n",
			"references/notes.md":   "Notes\n",
		} {
			target := filepath.Join(version.root, path)
			if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(target, []byte(content), 0o400); err != nil {
				t.Fatal(err)
			}
		}
	}
	return f
}

func TestSubscriptionFixture(t *testing.T) {
	f := newSubscriptionFixture(t)
	if _, err := os.Stat(f.runtimePath); !os.IsNotExist(err) || !filepath.IsAbs(f.runtimePath) {
		t.Fatalf("expected an absolute missing runtime path, got %q (%v)", f.runtimePath, err)
	}
	if f.versions[0].scriptDigest == f.versions[1].scriptDigest {
		t.Fatal("expected a script-only change")
	}
	for _, v := range f.versions {
		root := v.root + " moved"
		if err := os.Rename(v.root, root); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(root, "scripts", "read.py")
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if runtime.GOOS != "windows" && info.Mode().Perm()&0o333 != 0 {
			t.Fatalf("expected a read-only non-executable script, got %v", info.Mode())
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(raw)
		if hex.EncodeToString(sum[:]) != v.scriptDigest {
			t.Fatal("unexpected script digest after rename")
		}
	}
}
