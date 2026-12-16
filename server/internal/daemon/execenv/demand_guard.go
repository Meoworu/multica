package execenv

import (
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"time"
)

// No currently shipped CLI/version pair has passed the protected child-process
// matrix. A synthetic fixture is not authorization to run a real provider.
var ErrDemandGuard = errors.New("execution_guard_unavailable")

func DemandWriter(ctx context.Context, dir string) (func(), error) {
	f, err := openLockFile(filepath.Join(dir, "writer.lock"))
	if err != nil {
		return nil, err
	}
	for {
		ok, e := lockFileExclusiveNonBlocking(f)
		if e != nil {
			f.Close()
			return nil, e
		}
		if ok {
			return func() { f.Close() }, nil
		}
		select {
		case <-ctx.Done():
			f.Close()
			return nil, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// Reuse the same lock as ordinary task worktree maintenance.
func DemandRepoLock(root string) (func(), error) { return lockGitRoot(root, slog.Default()) }
