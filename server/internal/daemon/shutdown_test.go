package daemon

import (
	"sync"
	"testing"
	"time"
)

func TestShutdownCleanupWait(t *testing.T) {
	for _, finishes := range []bool{true, false} {
		t.Run(map[bool]string{true: "drained", false: "timed_out"}[finishes], func(t *testing.T) {
			d := newTestDaemon(t)
			var tasks sync.WaitGroup
			tasks.Add(1)
			if finishes {
				tasks.Done()
			} else {
				defer tasks.Done()
			}
			d.waitForTaskCleanup(&tasks, 50*time.Millisecond)
			if d.ShutdownCleanupConfirmed() != finishes {
				t.Fatalf("cleanup confirmed=%t after finishes=%t", d.ShutdownCleanupConfirmed(), finishes)
			}
		})
	}
}

func TestWorkbenchControlLost(t *testing.T) {
	d := &Daemon{cfg: Config{LocalControl: true}}
	d.localConnection(true)
	if !d.localResume(d.localStatus().Generation) {
		t.Fatal("resume")
	}
	d.activeTasks.Add(1)
	d.localFreeze()
	if d.tryEnterClaim() || d.localStatus().Active != 1 {
		t.Fatal("busy daemon must freeze")
	}
	d.cleanupUnconfirmed.Store(true)
	if d.localResume(d.localStatus().Generation) || d.ShutdownCleanupConfirmed() {
		t.Fatal("unconfirmed cleanup")
	}
}
