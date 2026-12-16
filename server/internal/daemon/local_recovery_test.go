package daemon

import (
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorkbenchDurableIntent(t *testing.T) {
	dir := t.TempDir()
	cfg := Config{LocalControl: true, LocalStateDir: dir, LocalWorkspace: "ws"}
	d := &Daemon{cfg: cfg}
	task := Task{ID: "one", WorkspaceID: "ws", DispatchedAt: "generation1", RuntimeID: "runtime", WorkspaceContext: "private content"}
	task.DispatchedAt = "rejected"
	if err := d.checkLocalAttempt(task, false); err != nil {
		t.Fatal(err)
	}
	task.DispatchedAt = "generation1"
	if d.beginLocalAttempt(task) != nil {
		t.Fatal("first dispatch blocked")
	}
	for _, phase := range []string{"running", "pending", "confirmed", "interrupted"} {
		if err := d.localDisposition(task.ID, phase); err != nil {
			t.Fatal(err)
		}
		restarted := &Daemon{cfg: cfg}
		task.DispatchedAt = "generation2"
		if restarted.beginLocalAttempt(task) == nil {
			t.Fatal("duplicate after " + phase)
		}
		body, err := os.ReadFile(filepath.Join(dir, terminalReportFileName(task.ID)))
		if err != nil || strings.Contains(string(body), "private content") || !strings.Contains(string(body), "generation1") {
			t.Fatal("unsafe or lost marker")
		}
	}
	task.ID = "wrong"
	task.WorkspaceID = "other"
	if d.beginLocalAttempt(task) == nil {
		t.Fatal("wrong workspace")
	}
	task.WorkspaceID = "ws"
	d.cfg.LocalStateDir = filepath.Join(dir, terminalReportFileName("one"))
	if d.beginLocalAttempt(task) == nil {
		t.Fatal("write failure must prevent execution")
	}
}

func TestWorkbenchRecoverBeforeDispatch(t *testing.T) {
	dir := t.TempDir()
	d := &Daemon{cfg: Config{LocalControl: true, LocalStateDir: dir, LocalWorkspace: "ws"}}
	if err := d.reconcileLocalAttempts(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bad.json"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if d.reconcileLocalAttempts(t.Context()) == nil {
		t.Fatal("corrupt evidence must block startup")
	}
}

func TestWorkbenchRejectedStartLeavesNoIntent(t *testing.T) {
	client := NewClient("https://daemon.test")
	status := http.StatusConflict
	client.client.Transport = startTaskTransport(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader("{}")), Header: make(http.Header)}, nil
	})
	task := startTestClaim()
	task.WorkspaceID = "ws"
	d := &Daemon{client: client, cfg: Config{LocalControl: true, LocalWorkspace: "ws", LocalStateDir: t.TempDir()}}
	if _, err := d.startTaskWithIntent(t.Context(), task); !errors.Is(err, errStartClaimRejected) {
		t.Fatalf("expected rejected claim, got %v", err)
	}
	task.DispatchedAt = "2026-09-17T09:00:01.123456Z"
	status = http.StatusOK
	if err := d.checkLocalAttempt(task, false); err != nil {
		t.Fatal(err)
	}
	if _, err := d.startTaskWithIntent(t.Context(), task); err != nil {
		t.Fatal(err)
	}
	if d.checkLocalAttempt(task, false) == nil {
		t.Fatal("duplicate accepted")
	}
}
