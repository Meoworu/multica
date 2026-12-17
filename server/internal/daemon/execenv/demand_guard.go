package execenv

import "log/slog"

// Reuse the same lock as ordinary task worktree maintenance.
func DemandRepoLock(root string) (func(), error) { return lockGitRoot(root, slog.Default()) }
