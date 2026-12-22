package service

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/util"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestMaterialOccupancyAcrossResourceBindings(t *testing.T) {
	pool := sharedTestPool(t)
	ctx := t.Context()
	// Both connections need to see the fixtures. Use a private schema and
	// transaction-local search paths to leave the shared pool untouched.
	schema := pgx.Identifier{"occupancy_" + util.UUIDToString(dbid.NewV7())}.Sanitize()
	if _, err := pool.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, err := pool.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Error(err)
		}
	}()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("CREATE TABLE " + schema + ".project_resource (id uuid, project_id uuid, resource_ref jsonb)")
	exec("CREATE TABLE " + schema + ".demand_workspace (id uuid, resource_id uuid, daemon_id text, pmo text, status text, state jsonb, lease_epoch bigint)")
	var demands [2]demandRecord
	for i, path := range []string{"/repo/", "/repo"} {
		d := demandRecord{ID: dbid.NewV7(), ResourceID: dbid.NewV7(), DaemonID: "daemon", PMO: "FD-7"}
		demands[i] = d
		exec("INSERT INTO "+schema+".project_resource VALUES ($1,$2,jsonb_build_object('local_path',$3::text))", d.ResourceID, dbid.NewV7(), path)
		exec("INSERT INTO "+schema+".demand_workspace VALUES ($1,$2,$3,$4,'preparing',$5,0)", d.ID, d.ResourceID, d.DaemonID, d.PMO, `{"materials":{"version":2}}`)
	}
	claim := func(i int) (bool, error) {
		d := demands[i]
		var busy bool
		err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, "SET LOCAL search_path TO "+schema); err != nil {
				return err
			}
			var err error
			busy, err = d.reserveMaterialDirectory(ctx, tx)
			if err != nil {
				return err
			}
			safety := "clear"
			if busy {
				safety = "occupied"
			}
			_, err = tx.Exec(ctx, `UPDATE demand_workspace SET lease_epoch=lease_epoch+1,status='awaiting_user',
    state=jsonb_set(state,'{materials,recovery}',jsonb_build_object('safety_check',$2::text)) WHERE id=$1`, d.ID, safety)
			return err
		})
		return busy, err
	}
	type result struct {
		index int
		busy  bool
		err   error
	}
	results := make(chan result, 2)
	for i := range demands {
		go func() { busy, err := claim(i); results <- result{i, busy, err} }()
	}
	a, b := <-results, <-results
	if a.err != nil || b.err != nil || a.busy == b.busy {
		t.Fatalf("expected exactly one owner: %+v %+v", a, b)
	}
	if a.busy {
		a, b = b, a
	}
	check := func(i int, want bool) {
		t.Helper()
		if busy, err := claim(i); err != nil || busy != want {
			t.Fatalf("claim %d: occupied=%v want=%v err=%v", i, busy, want, err)
		}
	}
	check(a.index, false)
	check(b.index, true)
	update := "UPDATE " + schema + ".demand_workspace SET "
	exec(update+"status='preparing' WHERE id=$1", demands[b.index].ID)
	check(a.index, false)
	exec(update+"status='released' WHERE id=$1", demands[a.index].ID)
	check(b.index, false)
	// A legacy record without reservation metadata must still protect its files.
	exec(update+"status='awaiting_user',state='{}' WHERE id=$1", demands[a.index].ID)
	check(b.index, true)
	exec(update+"daemon_id='other' WHERE id=$1", demands[a.index].ID)
	check(b.index, false)
}

func TestMaterialOccupancyDeniedByDaemon(t *testing.T) {
	d, _ := materialDecisionFixture()
	d.TaskID = dbid.NewV7()
	m := d.State.Materials
	m.Recovery = &protocol.MaterialRecovery{SafetyCheck: "clear"}
	q := &protocol.MaterialQuestion{Kind: "materials-conflict", QuestionID: util.UUIDToString(d.TaskID), TaskID: util.UUIDToString(d.IssueID), RunID: util.UUIDToString(d.RunID), SourceRevision: m.Input.SourceRevision, AvailableActions: []string{"recheck_conflict"}, Display: "occupied"}
	if err := d.acceptMaterialQuestion(protocol.DirectEvidence{MaterialQuestion: q, Question: q.Display}); err != nil {
		t.Fatal(err)
	}
	if m.Recovery.SafetyCheck != "occupied" {
		t.Fatal("denied claim kept the reservation")
	}
}
