package service

import (
	"encoding/json"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestWorkbenchChatTargetSnapshot(t *testing.T) {
	pool := newResolveOriginatorPool(t)
	ctx := t.Context()
	workspace, user, agent, _ := seedAttributionFixture(t, pool)
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	var project, chat pgtype.UUID
	if err := tx.QueryRow(ctx, `INSERT INTO project (workspace_id,title) VALUES ($1,'Folder snapshot') RETURNING id`, workspace).Scan(&project); err != nil {
		t.Fatal(err)
	}
	if err := tx.QueryRow(ctx, `INSERT INTO chat_session (workspace_id,agent_id,creator_id,project_id) VALUES ($1,$2,$3,$4) RETURNING id`, workspace, agent, user, project).Scan(&chat); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE agent_runtime SET daemon_id='fixture-device' WHERE workspace_id=$1 AND id=(SELECT runtime_id FROM agent WHERE id=$2)`, workspace, agent); err != nil {
		t.Fatal(err)
	}
	q := db.New(tx)
	params := db.CreateChatTaskParams{AgentID: util.MustParseUUID(agent), ChatSessionID: chat, InitiatorUserID: util.MustParseUUID(user), Workbench: true, Context: []byte(`{"existing":true}`)}
	enqueue := func() []byte {
		task, err := q.CreateChatTask(ctx, params)
		if err != nil {
			t.Fatal(err)
		}
		return task.Context
	}
	empty := enqueue()
	if _, err := tx.Exec(ctx, `INSERT INTO project_resource (workspace_id,project_id,resource_type,resource_ref) VALUES ($1,$2,'local_directory','{"daemon_id":"fixture-device","local_path":"/a"}')`, workspace, project); err != nil {
		t.Fatal(err)
	}
	bound := enqueue()
	params.Workbench = false
	ordinary := enqueue()
	for _, tc := range []struct {
		raw  []byte
		none bool
		path string
	}{{empty, true, ""}, {bound, false, "/a"}, {ordinary, false, ""}} {
		var snapshot struct {
			Existing bool
			Target   struct {
				None bool
				Path string
			} `json:"local_target"`
		}
		if json.Unmarshal(tc.raw, &snapshot) != nil || !snapshot.Existing || snapshot.Target.None != tc.none || snapshot.Target.Path != tc.path {
			t.Fatalf("incorrect snapshot %s", tc.raw)
		}
	}
}
