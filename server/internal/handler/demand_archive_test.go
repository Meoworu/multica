package handler

import (
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/storage"
	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestDemandArchiveRoundTrip(t *testing.T) {
	ws, rt := resourceInstallWorkspace(t)
	ctx := t.Context()
	t.Setenv("LOCAL_UPLOAD_DIR", t.TempDir())
	h := *testHandler
	h.Storage = storage.NewLocalStorageFromEnv()
	device := "archive-" + uuid.NewString()
	if _, err := testPool.Exec(ctx, "UPDATE agent_runtime SET owner_id=$1,daemon_id=$2,provider='codex' WHERE id=$3", testUserID, device, rt); err != nil {
		t.Fatal(err)
	}
	fx := testutil.New(testPool, ws, testUserID)
	agent := fx.Agent(t, "archive", rt, testutil.Cols{"runtime_mode": "local"})
	issue := fx.Issue(t, "archive", testutil.Cols{"status": "in_progress"})
	task := fx.Task(t, agent, testutil.Cols{"issue_id": issue, "runtime_id": rt, "status": "running"})
	id, run := uuid.NewString(), uuid.NewString()
	_, err := testPool.Exec(ctx, `INSERT INTO demand_workspace(id,workspace_id,project_id,issue_id,actor_id,resource_id,subscription_id,daemon_id,run_id,active_task_id,phase,status,owner,pmo,branch,lease_epoch)
 VALUES($1,$2,gen_random_uuid(),$3,$4,gen_random_uuid(),gen_random_uuid(),$5,$6,$7,'archive','archiving','flash','FD-1','FD-1',4)`, id, ws, issue, testUserID, device, run, task)
	if err != nil {
		t.Fatal(err)
	}
	router := chi.NewRouter()
	router.Handle("/tasks/{taskId}/archive", http.HandlerFunc(h.DaemonDemandArchive))
	content := "test evidence"
	hash := fmt.Sprintf("%x", sha256.Sum256([]byte(content)))
	url := fmt.Sprintf("/tasks/%s/archive?run_id=%s&demand_id=%s&epoch=4&revision=1&relative_path=specs/FD-1/spec.md&sha256=%s&manifest_digest=%s", task, run, id, hash, hash)
	call := func(method, target, body, machine string, expected int) string {
		t.Helper()
		r := newDaemonTokenRequest(method, target, nil, ws, machine)
		r.Body = io.NopCloser(strings.NewReader(body))
		r.ContentLength = int64(len(body))
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		if w.Code != expected {
			t.Fatalf("%s expected %d, got %d: %s", method, expected, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	call("POST", url, content, "other", 404)
	call("POST", strings.Replace(url, "epoch=4", "epoch=3", 1), content, device, 409)
	call("POST", url, "broken", device, 409)
	first := call("POST", url, content, device, 201)
	if first != call("POST", url, content, device, 200) || content != call("GET", url, "", device, 200) {
		t.Fatal("archive replay mismatch")
	}
	var count int
	if err = testPool.QueryRow(ctx, "SELECT count(*) FROM attachment WHERE workspace_id=$1 AND issue_id=$2", ws, issue).Scan(&count); err != nil || count != 1 {
		t.Fatalf("attachment count=%d, %v", count, err)
	}
}
