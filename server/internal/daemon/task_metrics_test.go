package daemon

import (
	"os/exec"
	"testing"
)

func TestTaskMetricsRepository(t *testing.T) {
	dir := t.TempDir()
	for _, args := range [][]string{{"init", "-q"}, {"config", "remote.origin.url", "https://example.invalid/team/sample.git"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if err := cmd.Run(); err != nil {
			t.Fatal(err)
		}
	}
	d := new(Daemon)
	d.cfg.LocalControl = true
	if got := d.metricRepository(t.Context(), dir); got != "sample" {
		t.Fatal(got)
	}
}
