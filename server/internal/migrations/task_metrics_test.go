package migrations

import (
	"os"
	"testing"

	"github.com/jackc/pgx/v5"
)

func TestTaskMetricsCaptureRollback(t *testing.T) {
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		t.Skip("requires isolated database")
	}
	ctx := t.Context()
	c, e := pgx.Connect(ctx, url)
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close(ctx)
	tx, e := c.Begin(ctx)
	if e != nil {
		t.Fatal(e)
	}
	defer tx.Rollback(ctx)
	applyMigrationFile(t, ctx, tx, "877_retire_business_tables.down.sql")
	for _, direction := range []string{"down", "up"} {
		b, e := os.ReadFile("../../migrations/847_task_metric_capture." + direction + ".sql")
		if e != nil {
			t.Fatal(e)
		}
		if _, e = tx.Exec(ctx, string(b)); e != nil {
			t.Fatal(e)
		}
	}
}

func TestManualAcceptanceMigrations(t *testing.T) {
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		t.Skip("requires isolated database")
	}
	ctx := t.Context()
	c, e := pgx.Connect(ctx, url)
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close(ctx)
	tx, e := c.Begin(ctx)
	if e != nil {
		t.Fatal(e)
	}
	defer tx.Rollback(ctx)
	applyMigrationFile(t, ctx, tx, "877_retire_business_tables.down.sql")

	apply := func(name string) {
		t.Helper()
		b, err := os.ReadFile("../../migrations/" + name + ".sql")
		if err != nil {
			t.Fatal(err)
		}
		if _, err = tx.Exec(ctx, string(b)); err != nil {
			t.Fatal(name, err)
		}
	}
	apply("851_freeze_self_test_metrics.down")
	apply("850_manual_status.down")
	apply("849_manual_acceptance.down")
	var ws string
	if err := tx.QueryRow(ctx, "INSERT INTO workspace(name,slug,issue_prefix) VALUES ('fixture',gen_random_uuid()::text,'FIX') RETURNING id").Scan(&ws); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, "INSERT INTO issue_status(workspace_id,key,name,category,color,position) VALUES($1,'pending_self_test','Legacy','started','#123456',1)", ws); err != nil {
		t.Fatal(err)
	}
	apply("849_manual_acceptance.up")
	apply("850_manual_status.up")
	apply("851_freeze_self_test_metrics.up")
	var system, custom int
	if err := tx.QueryRow(ctx, "SELECT count(*) FILTER(WHERE is_system AND key IN ('pending_self_test','awaiting_confirmation')), count(*) FILTER(WHERE NOT is_system AND key LIKE 'custom_%' AND name='Legacy') FROM issue_status WHERE workspace_id=$1", ws).Scan(&system, &custom); err != nil || system != 2 || custom != 1 {
		t.Fatal(err, system, custom)
	}
}
