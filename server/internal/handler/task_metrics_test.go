package handler

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestTaskMetricsPageDenied(t *testing.T) {
	t.Setenv("MULTICA_LOCAL_MODE", "1")
	t.Setenv("JWT_SECRET", "test")
	w := httptest.NewRecorder()
	new(Handler).TaskMetrics(w, httptest.NewRequest("GET", "/status", nil))
	if w.Code != 403 {
		t.Fatalf("page access: %d", w.Code)
	}
}

func TestTaskMetricsDispatchRechecksProject(t *testing.T) {
	t.Setenv("MULTICA_LOCAL_MODE", "1")
	t.Setenv("JWT_SECRET", "test")
	f := newPrivateProjectFixture(t)
	tx, err := testPool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(t.Context())
	if _, err = tx.Exec(t.Context(), "SET LOCAL multica.metrics=on"); err != nil {
		t.Fatal(err)
	}
	if _, err = tx.Exec(t.Context(), "UPDATE issue SET status='done' WHERE id=$1", f.secretIssue); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer metricsScopes.Delete(parseUUID(testWorkspaceID))
	mac := hmac.New(sha256.New, []byte("test"))
	mac.Write([]byte("local-task-metrics-v1"))
	r := protocol.TaskMetricsRequest{Target: strings.Repeat("a", 64)}
	call := func(op string, want int, out any) {
		t.Helper()
		req := withURLParam(newRequest("POST", "/api/workspaces/"+testWorkspaceID+"/task-metrics/"+op, r), "id", testWorkspaceID)
		req.Header.Set("X-Metrics-Local", hex.EncodeToString(mac.Sum(nil)))
		w := httptest.NewRecorder()
		testHandler.TaskMetrics(w, req)
		if w.Code != want {
			t.Fatalf("%s got %d: %s", op, w.Code, w.Body.String())
		}
		if out != nil {
			if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
				t.Fatal(err)
			}
		}
	}
	call("authorization", 200, &r)
	r.Issue = f.secretIssue
	call("preview", 200, &map[string]any{})
	for _, suffix := range []string{"", "&skipUsage=1"} {
		req := withURLParam(newRequest("GET", "/api/workspaces/"+testWorkspaceID+"/task-metrics/queue?target="+r.Target+suffix, nil), "id", testWorkspaceID)
		req.Header.Set("X-Metrics-Local", hex.EncodeToString(mac.Sum(nil)))
		w := httptest.NewRecorder()
		testHandler.TaskMetrics(w, req)
		if w.Code != 200 || !strings.Contains(w.Body.String(), f.secretIssue) {
			t.Fatalf("queue: %d %s", w.Code, w.Body.String())
		}
		var queue map[string]json.RawMessage
		if err := json.Unmarshal(w.Body.Bytes(), &queue); err != nil {
			t.Fatal(err)
		}
		if _, ok := queue["maintenance"]; ok != (suffix == "") {
			t.Fatalf("unexpected maintenance response for %q", suffix)
		}
	}
	r.Issue = ""
	var claims []service.MetricClaim
	call("claim", 200, &claims)
	for _, c := range claims {
		if c.Issue == f.secretIssue {
			r.Lease, r.Digest, r.Issue, r.Revision = c.Lease, c.Digest, c.Issue, c.Revision
		}
	}
	if r.Issue == "" {
		t.Fatal("missing claim")
	}
	call("intent", 200, nil)
	removeProjectMemberRow(t, f.projectID, testUserID)
	call("dispatch", 404, nil)
	call("preview", 404, nil)
	var reserved bool
	if err = testPool.QueryRow(t.Context(), "SELECT status='reserved' AND intent IS NULL FROM task_metric_outbox WHERE workspace_id=$1 AND issue_id=$2", testWorkspaceID, f.secretIssue).Scan(&reserved); err != nil || !reserved {
		t.Fatal("unauthorized dispatch armed", err)
	}
}

func TestMetricCleanupToken(t *testing.T) {
	t.Setenv("MULTICA_LOCAL_MODE", "1")
	t.Setenv("JWT_SECRET", "test")
	f := newPrivateProjectFixture(t)
	ctx := t.Context()
	_, err := testPool.Exec(ctx, `INSERT INTO task_metric_outbox(workspace_id,issue_id,title,status,created_at,ended_at,failure_since)
 VALUES($1,$2,'cleanup','retry',now(),now(),now()-interval '31 days')`, testWorkspaceID, f.secretIssue)
	if err != nil {
		t.Fatal(err)
	}
	mac := hmac.New(sha256.New, []byte("test"))
	mac.Write([]byte("local-task-metrics-v1"))
	call := func(op, token string, want int) string {
		t.Helper()
		req := withURLParam(newRequest("POST", "/api/workspaces/"+testWorkspaceID+"/task-metrics/"+op, map[string]string{"token": token}), "id", testWorkspaceID)
		req.Header.Set("X-Metrics-Local", hex.EncodeToString(mac.Sum(nil)))
		w := httptest.NewRecorder()
		testHandler.TaskMetrics(w, req)
		if w.Code != want {
			t.Fatalf("%s %d: %s", op, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	var preview struct {
		Token string
		Rows  []service.CleanupItem
	}
	if err = json.Unmarshal([]byte(call("cleanup-preview", "", 200)), &preview); err != nil || preview.Token == "" {
		t.Fatal(err)
	}
	found := false
	for _, row := range preview.Rows {
		if row.Issue == f.secretIssue {
			found = true
		}
	}
	if !found {
		t.Fatal("missing eligible row")
	}
	removeProjectMemberRow(t, f.projectID, testUserID)
	call("cleanup-confirm", preview.Token, 200)
	call("cleanup-confirm", preview.Token, 409)
	var status string
	if err = testPool.QueryRow(ctx, "SELECT status FROM task_metric_outbox WHERE issue_id=$1", f.secretIssue).Scan(&status); err != nil || status != "retry" {
		t.Fatal(status, err)
	}
}
