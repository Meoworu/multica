package migrations

import (
	"os"
	"testing"

	"github.com/jackc/pgx/v5"
)

func TestNativeTaskMetricsMigration(t *testing.T) {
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
	check := func(want int) {
		t.Helper()
		var n int
		err := tx.QueryRow(ctx, `SELECT count(*) FROM pg_trigger
			WHERE tgrelid IN ('issue'::regclass, 'demand_workspace'::regclass)
			AND tgname IN ('metric_demand','capture_general_metric','delete_manual_acceptance')`).Scan(&n)
		if err != nil || n != want {
			t.Fatalf("business triggers: got %d, want %d, err %v", n, want, err)
		}
	}
	retirement := func(direction string) {
		t.Helper()
		sql, err := os.ReadFile("../../migrations/877_retire_business_tables." + direction + ".sql")
		if err != nil {
			t.Fatal(err)
		}
		if _, err = tx.Exec(ctx, string(sql)); err != nil {
			t.Fatal(err)
		}
	}
	verifyRetired := func() {
		t.Helper()
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM pg_class WHERE relnamespace=current_schema()::regnamespace AND relname IN ('issue_question_execution','issue_question_reply','issue_question','development_request','demand_request','demand_archive','demand_action','demand_decision','demand_step','manual_acceptance_event','manual_acceptance_round','confirmation_event','confirmation_notice','confirmation_decision','demand_workspace')`).Scan(&n); err != nil || n != 0 {
			t.Fatalf("remaining tables %d: %v", n, err)
		}
	}
	verifyRetired()
	retirement("down")
	check(0)
	for _, direction := range []string{"down", "up"} {
		sql, err := os.ReadFile("../../migrations/868_native_task_metrics." + direction + ".sql")
		if err != nil {
			t.Fatal(err)
		}
		if _, err = tx.Exec(ctx, string(sql)); err != nil {
			t.Fatal(err)
		}
		if direction == "down" {
			check(3)
		} else {
			check(0)
		}
	}
	retirement("up")
	verifyRetired()
}
