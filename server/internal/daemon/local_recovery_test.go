package daemon

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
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

func TestLocalReplayDefersUnverifiedRecord(t *testing.T) {
	cfg := Config{LocalControl: true, LocalWorkspace: "ws", LocalStateDir: t.TempDir(), WorkspacesRoot: t.TempDir()}
	d := &Daemon{cfg: cfg, logger: slog.Default(), terminalReports: newTerminalReportStore(cfg)}
	if err := d.terminalReports.enqueue(terminalTaskReport{kind: terminalTaskReportComplete, taskID: "pending", output: "result"}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(cfg.LocalStateDir, terminalReportFileName("pending"))
	for _, record := range []string{"{", `{"ID":"pending","Workspace":"other"}`, `{"ID":"pending","Workspace":"ws","Phase":"quarantined"}`} {
		if err := os.WriteFile(path, []byte(record), 0600); err != nil {
			t.Fatal(err)
		}
		want := 1
		if strings.Contains(record, "quarantined") {
			want = 0
		}
		if pending, delivered := d.replayPendingTerminalReports(t.Context()); pending != want || delivered != 0 {
			t.Fatalf("pending=%d delivered=%d", pending, delivered)
		}
	}
}

func TestLocalIsolation(t *testing.T) {
	for _, tc := range []struct {
		status  int
		body    string
		isolate bool
	}{
		{404, `{"error":"task not found"}`, true}, {401, `{"error":"task not found"}`, false}, {404, `{"error":"workspace not found"}`, false}, {404, "task not found", false}, {500, "{}", false},
	} {
		client := NewClient("https://daemon.test")
		calls := 0
		client.client.Transport = startTaskTransport(func(req *http.Request) (*http.Response, error) {
			status, body := tc.status, tc.body
			if strings.Contains(req.URL.Path, "/good/") {
				status, body = 200, `{"status":"completed"}`
			} else {
				calls++
			}
			return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
		})
		d := &Daemon{client: client, cfg: Config{LocalControl: true, LocalWorkspace: "ws", LocalStateDir: t.TempDir()}}
		task := Task{ID: "lost", WorkspaceID: "ws", DispatchedAt: "one", RuntimeID: "runtime"}
		if err := d.beginLocalAttempt(task); err != nil {
			t.Fatal(err)
		}
		good := task
		good.ID = "good"
		if err := d.beginLocalAttempt(good); err != nil {
			t.Fatal(err)
		}
		if err := d.reconcileLocalAttempts(t.Context()); (err == nil) != tc.isolate {
			t.Fatalf("%v: %v", tc, err)
		}
		if isolated, err := d.localReplayIsolated(task.ID); err != nil || isolated != tc.isolate {
			t.Fatal("wrong replay decision")
		}
		if tc.isolate {
			d.cfg.WorkspacesRoot = t.TempDir()
			d.terminalReports = newTerminalReportStore(d.cfg)
			if err := d.terminalReports.enqueue(terminalTaskReport{kind: terminalTaskReportComplete, taskID: task.ID, output: "private result"}); err != nil {
				t.Fatal(err)
			}
			if pending, delivered := d.replayPendingTerminalReports(t.Context()); pending != 0 || delivered != 0 {
				t.Fatal("isolated result scheduled")
			}
			items, err := d.terminalReports.list()
			if err != nil || len(items) != 1 || items[0].report.output != "private result" {
				t.Fatal("pending result lost")
			}
			if d.reconcileLocalAttempts(t.Context()) != nil || calls != 1 || d.beginLocalAttempt(task) == nil {
				t.Fatal("replayed isolated task")
			}
			b, _ := os.ReadFile(filepath.Join(d.cfg.LocalStateDir, terminalReportFileName("good")))
			if !strings.Contains(string(b), "confirmed") {
				t.Fatal("did not reconcile other task")
			}
		}
	}
}

func TestLocalHealthRequiresAllRegisteredTools(t *testing.T) {
	d := &Daemon{cfg: Config{LocalControl: true}, workspaces: map[string]*workspaceState{"ws": {runtimeIDs: []string{"a", "b"}}}, runtimeIndex: map[string]Runtime{"a": {Provider: "claude"}, "b": {Provider: "codex"}}}
	d.localConnection(true)
	d.localHeartbeat("a")
	if d.localStatus().Healthy {
		t.Fatal("missing confirmation")
	}
	d.localHeartbeat("b")
	if !d.localStatus().Healthy {
		t.Fatal("both tools acknowledged")
	}
	d.localConnection(false)
	d.localConnection(true)
	if d.localStatus().Healthy {
		t.Fatal("stale confirmations")
	}
}

func TestLocalIsolationRollbackCopy(t *testing.T) {
	original := t.TempDir()
	copyDir := t.TempDir()
	isolated := localAttempt{ID: "old", Workspace: "ws", Runtime: "runtime", Dispatch: "first", Target: "fingerprint", Phase: "quarantined", PreviousPhase: "pending", Reason: "task_not_visible", IsolatedAt: "2026-01-01T00:00:00Z"}
	name := terminalReportFileName(isolated.ID)
	if err := writeDurableRecord(original, name, isolated); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(filepath.Join(original, name))
	if err != nil {
		t.Fatal(err)
	}
	var restored localAttempt
	if err := json.Unmarshal(before, &restored); err != nil {
		t.Fatal(err)
	}
	restored.Phase = restored.PreviousPhase
	restored.PreviousPhase, restored.Reason, restored.IsolatedAt = "", "", ""
	if err := writeDurableRecord(copyDir, name, restored); err != nil {
		t.Fatal(err)
	}
	old := &Daemon{cfg: Config{LocalControl: true, LocalWorkspace: "ws", LocalStateDir: copyDir}}
	if old.checkLocalAttempt(Task{ID: "old", WorkspaceID: "ws", DispatchedAt: "second"}, false) == nil {
		t.Fatal("rollback lost duplicate protection")
	}
	after, err := os.ReadFile(filepath.Join(original, name))
	if err != nil || string(before) != string(after) {
		t.Fatal("rollback modified live record")
	}
}
