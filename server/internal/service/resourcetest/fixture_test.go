package resourcetest

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"testing"
)

func TestFixture(t *testing.T) {
	a := Build(Multi)
	if len(Build(Single).Files) != 4 {
		t.Fatal("single-file release")
	}
	for _, v := range []Variant{ScriptUpdate, BadDigest, ConflictingUpdate} {
		r := Build(v)
		if bytes.Equal(a.Manifest, r.Manifest) {
			t.Fatal("manifest unchanged")
		}
		for k, b := range r.Files {
			if bytes.Equal(b, a.Files[k]) == (k == Script) {
				t.Fatalf("unexpected change set: %s", k)
			}
			matched := bytes.Contains(r.Manifest, fmt.Appendf(nil, "%x", sha256.Sum256(b)))
			if matched == (v == BadDigest && k == Script) {
				t.Fatalf("digest: %s", k)
			}
		}
	}
}
