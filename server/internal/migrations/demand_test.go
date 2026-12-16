package migrations

import (
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func TestDemandWorkspaceExclusion(t *testing.T) {
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		t.Skip("requires migrated Postgres")
	}
	ctx := t.Context()
	c, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close(ctx)
	tx, err := c.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	ws, issue, res := uuid.New(), uuid.New(), uuid.New()
	insert := func(workspace, original uuid.UUID, branch string, want int64) {
		t.Helper()
		tag, err := tx.Exec(ctx, `INSERT INTO demand_workspace(workspace_id,issue_id,project_id,actor_id,resource_id,daemon_id,subscription_id,pmo,branch,owner)
 VALUES ($1,$2,gen_random_uuid(),gen_random_uuid(),$3,'local',gen_random_uuid(),'FD-1',$4,'flash') ON CONFLICT DO NOTHING`, workspace, original, res, branch)
		if err != nil || tag.RowsAffected() != want {
			t.Fatalf("insert %v: %v, want %d", tag, err, want)
		}
	}
	insert(ws, issue, "FD-1", 1)
	insert(ws, issue, "FD-2", 0)
	insert(ws, uuid.New(), "FD-1", 0)
	insert(ws, uuid.New(), "FD-2", 1)
	insert(uuid.New(), issue, "FD-1", 1)
	for _, s := range []string{"blocked", "cancelled_retained", "archived", "released"} {
		if _, err := tx.Exec(ctx, "UPDATE demand_workspace SET status=$1 WHERE workspace_id=$2 AND issue_id=$3", s, ws, issue); err != nil {
			t.Fatal(err)
		}
		var want int64
		if s == "released" {
			want = 1
		}
		insert(ws, uuid.New(), "FD-1", want)
	}
}
