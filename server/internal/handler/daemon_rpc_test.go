package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/multica-ai/multica/server/internal/daemonws"
	"github.com/multica-ai/multica/server/internal/util"
	"github.com/multica-ai/multica/server/pkg/dbid"
)

// TestDaemonRPCHandler_TasksClaim pins the WS-first claim binding (MUL-4257):
// a tasks.claim RPC, driven with the WS connection's identity, reuses the HTTP
// claim handler and claims a queued task for the daemon's runtime.
func TestDaemonRPCHandler_TasksClaim(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	rt := createClaimReclaimRuntime(t, ctx, "WS claim rt")
	a, i := createClaimReclaimAgentAndIssue(t, ctx, rt, "WS claim agent")
	taskID := seedQueuedIssueTask(t, ctx, a, rt, i)

	identity := daemonws.ClientIdentity{
		// User-credential connection (the runtime owner): no daemon id.
		UserID:       testUserID,
		WorkspaceID:  testWorkspaceID,
		WorkspaceIDs: []string{testWorkspaceID},
		RuntimeIDs:   []string{rt},
	}
	body, _ := json.Marshal(map[string]any{
		"daemon_id":   "ws-daemon",
		"runtime_ids": []string{rt},
		"max_tasks":   5,
	})

	status, respBody, err := testHandler.DaemonRPCHandler(ctx, identity, "tasks.claim", body)
	if err != nil {
		t.Fatalf("DaemonRPCHandler: %v", err)
	}
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", status, string(respBody))
	}
	var resp batchClaimReceiptResponse
	if err := json.Unmarshal(respBody, &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(resp.Tasks) != 1 || resp.Tasks[0].ID != taskID {
		t.Fatalf("claimed %+v, want the queued task %s", resp.Tasks, taskID)
	}
	if resp.Tasks[0].RuntimeID != rt {
		t.Fatalf("claimed runtime = %s, want %s", resp.Tasks[0].RuntimeID, rt)
	}

	var dbStatus string
	if err := testPool.QueryRow(ctx, `SELECT status FROM agent_task_queue WHERE id = $1`, taskID).Scan(&dbStatus); err != nil {
		t.Fatalf("read status: %v", err)
	}
	if dbStatus != "dispatched" {
		t.Fatalf("task status = %s, want dispatched", dbStatus)
	}
}

// TestDaemonRPCHandler_UnknownMethod returns 404 for an unknown method.
func TestDaemonRPCHandler_UnknownMethod(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	status, _, err := testHandler.DaemonRPCHandler(context.Background(),
		daemonws.ClientIdentity{DaemonID: "ws-daemon"}, "does.not.exist", nil)
	if status != http.StatusNotFound || err == nil {
		t.Fatalf("status=%d err=%v, want 404 + error", status, err)
	}
}

func TestLocalClaimRevokedPAT(t *testing.T) {
	if testPool == nil || testHandler == nil {
		t.Skip("database not available")
	}
	t.Setenv("MULTICA_LOCAL_MODE", "1")
	ctx := t.Context()
	hash := util.UUIDToString(dbid.NewV7())
	_, err := testPool.Exec(ctx, `INSERT INTO personal_access_token(user_id,name,token_hash,token_prefix,scopes,workspace_id) VALUES($1,'fixture',$2,'fixture','{full}',$3)`, testUserID, hash, testWorkspaceID)
	if err != nil {
		t.Fatal(err)
	}
	defer testPool.Exec(context.Background(), "DELETE FROM personal_access_token WHERE token_hash=$1", hash)
	identity := daemonws.ClientIdentity{UserID: testUserID, PersonalAccessToken: &daemonws.PersonalAccessToken{TokenHash: hash, WorkspaceID: testWorkspaceID, Scopes: []string{"full"}}}
	rt := createClaimReclaimRuntime(t, ctx, "Local claim")
	a, i := createClaimReclaimAgentAndIssue(t, ctx, rt, "Local claim agent")
	body, _ := json.Marshal(map[string]any{"daemon_id": "ws-daemon", "runtime_ids": []string{rt}, "max_tasks": 1})
	claim := func() int {
		status, _, _ := testHandler.DaemonRPCHandler(ctx, identity, "tasks.claim", body)
		return status
	}
	if claim() != 200 {
		t.Fatal("valid token rejected")
	}
	if _, err = testPool.Exec(ctx, "UPDATE personal_access_token SET revoked=true WHERE token_hash=$1", hash); err != nil {
		t.Fatal(err)
	}
	task := seedQueuedIssueTask(t, ctx, a, rt, i)
	if claim() != 401 {
		t.Fatal("revoked credential reused")
	}
	var state string
	if err := testPool.QueryRow(ctx, "SELECT status FROM agent_task_queue WHERE id=$1", task).Scan(&state); err != nil || state != "queued" {
		t.Fatal("revoked session received work", err)
	}
}
