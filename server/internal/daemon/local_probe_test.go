package daemon

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWorkbenchTools(t *testing.T) {
	for mask := 0; mask < 4; mask++ {
		dir := t.TempDir()
		for i, name := range []string{"codex", "claude", "cursor"} {
			if mask&(1<<i) != 0 || name == "cursor" {
				if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\nexit 1\n"), 0700); err != nil {
					t.Fatal(err)
				}
			}
		}
		tools := probeWorkbenchTools([]string{dir})
		for i, name := range []string{"codex", "claude", "cursor"} {
			if _, ok := tools[name]; ok != (mask&(1<<i) != 0) {
				t.Fatalf("mask %d: unexpected tool %s", mask, name)
			}
		}
	}
}
