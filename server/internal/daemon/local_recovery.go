package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// A task ID is stable across redelivery. A user-confirmed retry creates a
// separate task. Keep only a target fingerprint, never the prompt or output.
type localAttempt struct {
	ID, Workspace, Runtime, Dispatch, Target, Phase string
	PreviousPhase                                   string `json:",omitempty"`
	IsolatedAt                                      string `json:",omitempty"`
	Reason                                          string `json:",omitempty"`
}

func (d *Daemon) startTaskWithIntent(ctx context.Context, task Task, capabilities ...string) (bool, error) {
	negotiated, err := d.client.StartTask(ctx, task, capabilities...)
	if err != nil {
		return false, err
	}
	if err := d.beginLocalAttempt(task); err != nil {
		return false, errors.New("cannot persist local execution intent")
	}
	return negotiated, nil
}

func (d *Daemon) beginLocalAttempt(task Task) error {
	return d.checkLocalAttempt(task, true)
}

// Before StartTask the dispatch may still be rejected. Check for prior
// execution then, but persist intent only for an accepted claim.
func (d *Daemon) checkLocalAttempt(task Task, persist bool) error {
	if !d.cfg.LocalControl {
		return nil
	}
	if task.WorkspaceID != d.cfg.LocalWorkspace || task.ID == "" || task.DispatchedAt == "" || d.cfg.LocalStateDir == "" {
		return errors.New("unverified local dispatch")
	}
	d.localRecordMu.Lock()
	defer d.localRecordMu.Unlock()
	dir := d.cfg.LocalStateDir
	if err := ensureTerminalReportDir(dir); err != nil {
		return err
	}
	name := terminalReportFileName(task.ID)
	if _, err := os.Lstat(filepath.Join(dir, name)); !errors.Is(err, os.ErrNotExist) {
		return errors.New("prior local attempt requires review")
	}
	if !persist {
		return nil
	}
	target, err := json.Marshal(task.ProjectResources)
	if err != nil {
		return err
	}
	return writeDurableRecord(dir, name, localAttempt{ID: task.ID, Workspace: task.WorkspaceID, Runtime: task.RuntimeID, Dispatch: task.DispatchedAt, Target: fmt.Sprintf("%x", sha256.Sum256(target)), Phase: "running"})
}

func (d *Daemon) localDisposition(id, phase string) error {
	if !d.cfg.LocalControl {
		return nil
	}
	d.localRecordMu.Lock()
	defer d.localRecordMu.Unlock()
	name := terminalReportFileName(id)
	body, err := os.ReadFile(filepath.Join(d.cfg.LocalStateDir, name))
	// Validation errors before launch have no execution record.
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var record localAttempt
	if json.Unmarshal(body, &record) != nil || record.ID != id || record.Workspace != d.cfg.LocalWorkspace {
		return errors.New("local execution identity mismatch")
	}
	if record.Phase == "quarantined" {
		return errors.New("task isolated")
	}
	record.Phase = phase
	return writeDurableRecord(d.cfg.LocalStateDir, name, record)
}

func (d *Daemon) reconcileLocalAttempts(ctx context.Context) error {
	if !d.cfg.LocalControl {
		return nil
	}
	if err := ensureTerminalReportDir(d.cfg.LocalStateDir); err != nil {
		return err
	}
	entries, err := os.ReadDir(d.cfg.LocalStateDir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		body, err := os.ReadFile(filepath.Join(d.cfg.LocalStateDir, e.Name()))
		var a localAttempt
		if err != nil || !e.Type().IsRegular() || json.Unmarshal(body, &a) != nil || a.Workspace != d.cfg.LocalWorkspace || terminalReportFileName(a.ID) != e.Name() {
			return errors.New("unverified local execution record")
		}
		if a.Phase == "confirmed" || a.Phase == "quarantined" {
			continue
		}
		var remote struct {
			Status   string `json:"status"`
			Dispatch string `json:"dispatched_at"`
			Runtime  string `json:"runtime_id"`
		}
		path := "/api/daemon/tasks/" + url.PathEscape(a.ID) + "/status?workbench=1"
		if err := d.client.getJSON(ctx, path, &remote); err != nil {
			var req *requestError
			var body struct{ Error string }
			if a.ID != "" && a.Runtime != "" && a.Dispatch != "" && errors.As(err, &req) && req.Method == "GET" && req.Path == path && req.StatusCode == 404 && json.Unmarshal([]byte(req.Body), &body) == nil && body.Error == "task not found" {
				a.PreviousPhase, a.Phase, a.Reason, a.IsolatedAt = a.Phase, "quarantined", "task_not_visible", time.Now().UTC().Format(time.RFC3339Nano)
				if err := writeDurableRecord(d.cfg.LocalStateDir, e.Name(), a); err != nil {
					return err
				}
				continue
			}
			return errors.New("local execution requires reconciliation")
		}
		pending := false
		if d.terminalReports != nil {
			_, err = os.Stat(filepath.Join(d.terminalReports.dir, e.Name()))
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			pending = err == nil
		}
		if pending && (remote.Dispatch != a.Dispatch || remote.Runtime != a.Runtime) {
			return errors.New("pending result belongs to a different claim")
		}
		if pending {
			continue
		}
		switch remote.Status {
		case "completed", "failed", "cancelled":
			if remote.Status == "failed" && a.Phase == "interrupted" {
				// Keep the manual retry visible until the owner acknowledges it.
				continue
			}
			if err := d.localDisposition(a.ID, "confirmed"); err != nil {
				return err
			}
		case "running", "dispatched", "waiting_local_directory":
			if remote.Dispatch != a.Dispatch || remote.Runtime != a.Runtime {
				return errors.New("local execution requires review")
			}
			if err := d.localDisposition(a.ID, "interrupted"); err != nil {
				return err
			}
			if err := d.client.FailTask(ctx, a.ID, "Execution interrupted. Check local changes before retrying.", "", "", "", "agent_error", false, "", ""); err != nil {
				return err
			}
		case "queued":
			if err := d.localDisposition(a.ID, "interrupted"); err != nil {
				return err
			}
		default:
			return errors.New("unrecognized local task status")
		}
	}
	return nil
}

// Validation failures may have a pending report without an execution record.
func (d *Daemon) localReplayIsolated(id string) (bool, error) {
	if !d.cfg.LocalControl {
		return false, nil
	}
	body, err := os.ReadFile(filepath.Join(d.cfg.LocalStateDir, terminalReportFileName(id)))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	var a localAttempt
	if err != nil || json.Unmarshal(body, &a) != nil || a.ID != id || a.Workspace != d.cfg.LocalWorkspace {
		return false, errors.New("unverified local execution record")
	}
	return a.Phase == "quarantined", nil
}
