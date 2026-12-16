package daemon

import (
	"context"
	"path/filepath"
	"time"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

// The verifier must attest the installed provider version and process-tree
// restrictions before dispatch. Real provider adapters are intentionally absent
// until independently certified. Members never receive the task-scoped token.
type demandAdapter struct {
	verify  func() bool
	member  demandMember
	inspect func(context.Context, Task, string, map[string]string) error
	beta    func(context.Context, string, string, string) (string, error)
}

func (a demandAdapter) ready() bool {
	return a.verify != nil && a.verify() && a.member != nil && a.inspect != nil && a.beta != nil
}
func (d *Daemon) demandHeartbeat(ctx context.Context, cancel context.CancelFunc, t Task) {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if d.demandReport(ctx, t, nil, "heartbeat", "", map[string]any{}) != nil {
				cancel()
				return
			}
		}
	}
}

// Reconcile only the two narrow windows between a Git ref update and the
// owner record. Never reinterpret an unrecognized HEAD as our own.
func (w *demandWorkspace) recoverHead(ctx context.Context, c *protocol.DemandContext) error {
	if c.Command != protocol.DemandDeliver || c.Approval == nil || c.Epoch <= w.Epoch {
		return errOwnership
	}
	var a demandAction
	copy := *c.Approval
	copy.ReconfirmedCommit = ""
	if demandRead(filepath.Join(w.home(), "delivery.json"), &a) != nil || a.Approval != demandMapDigest(copy) {
		return errUnknown
	}
	head, e := w.git(ctx, "rev-parse", "HEAD")
	if e != nil {
		return errUnknown
	}
	switch {
	case a.Status == "committing" && head == a.Feature && w.Head == w.BaseSHA:
		v, e := w.git(ctx, "show", "-s", "--format=%T %P", head)
		if e != nil || v != copy.CandidateTree+" "+copy.Head {
			return errUnknown
		}
	case a.Status == "merging" && head == a.Pushed && w.Head == a.Feature:
		v, e := w.git(ctx, "show", "-s", "--format=%P", head)
		if e != nil || v != a.Feature+" "+a.Master {
			return errUnknown
		}
	default:
		return errUnknown
	}
	w.Head = head
	return w.verify(ctx)
}
