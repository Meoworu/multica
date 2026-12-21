package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

type generalPreparation struct {
	Head, Tree, Inputs string
}

// Record the initial clean checkout before sending prepared. A new task ID
// can retry the same run, but never adopt a directory from another run.
func (w *demandWorkspace) prepareGeneralRun(ctx context.Context, state string, c *protocol.DemandContext) (protocol.GeneralEvidence, string, error) {
	var empty protocol.GeneralEvidence
	if w.BaseSHA != "" {
		if err := w.prepareGeneral(ctx); err != nil {
			return empty, "", err
		}
		ev, err := w.generalSnapshot(ctx)
		return ev, "", err
	}
	if !filepath.IsAbs(state) {
		return empty, "", errOwnership
	}
	dir := filepath.Join(state, "general-preparations")
	if err := ensureTerminalReportDir(dir); err != nil {
		return empty, "", err
	}
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return empty, "", err
	}
	rel, err := filepath.Rel(w.Tree, dir)
	if err != nil || filepath.IsLocal(rel) {
		return empty, "", errOwnership
	}
	key, _ := json.Marshal([]string{c.WorkspaceID, c.ProjectID, c.ResourceID, c.DaemonID, c.DemandID, w.Tree, w.Issue, w.Branch, w.RunID, w.FeatureRel})
	name := demandDigest(key) + ".json"
	path := filepath.Join(dir, name)
	var saved generalPreparation
	_, err = os.Lstat(path)
	retry := err == nil
	if retry {
		if demandRead(path, &saved) != nil || !demandHex.MatchString(saved.Head) {
			return empty, "", errOwnership
		}
		w.BaseSHA = saved.Head
	} else if !errors.Is(err, os.ErrNotExist) {
		return empty, "", err
	}
	if err = w.prepareGeneral(ctx); err != nil {
		return empty, "", err
	}
	ev, err := w.generalSnapshot(ctx)
	if err != nil {
		return empty, "", err
	}
	current := generalPreparation{w.BaseSHA, ev.Tree, ev.Inputs}
	if ev.Diff != "" || retry && saved != current {
		return empty, "", errOwnership
	}
	if !retry {
		if err = writeDurableRecord(dir, name, current); err != nil {
			return empty, "", err
		}
	}
	return ev, path, nil
}
