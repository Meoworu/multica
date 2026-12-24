package migrations

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestResourceWorkspaceCleanup(t *testing.T) {
	cleanup, err := os.ReadFile("../../pkg/db/queries/workspace_delete.sql")
	if err != nil {
		t.Fatal(err)
	}
	up := readMigrationFile(t, "833_resource_subscriptions.up.sql")
	down := readMigrationFile(t, "833_resource_subscriptions.down.sql")
	for _, table := range strings.Split(up, "CREATE TABLE IF NOT EXISTS ")[1:] {
		name := strings.Fields(table)[0]
		if !strings.Contains(string(cleanup), "DELETE FROM "+name+" WHERE workspace_id = $1)") || !strings.Contains(down, "DROP TABLE IF EXISTS "+name+";") {
			t.Errorf("missing cleanup for %s", name)
		}
	}
}

func TestResourceSubscriptionsMigrations(t *testing.T) {
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		t.Skip("requires DATABASE_URL")
	}
	ctx := t.Context()
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	schema := pgx.Identifier{"resources_" + uuid.NewString()}.Sanitize()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := conn.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("CREATE SCHEMA " + schema)
	defer exec("DROP SCHEMA " + schema + " CASCADE")
	exec("SET search_path TO " + schema)
	apply := func(name string) { t.Helper(); applyMigrationFile(t, ctx, conn, name+".sql") }
	tables := func(want int) {
		t.Helper()
		var n int
		if err := conn.QueryRow(ctx, "SELECT count(*) FROM pg_tables WHERE schemaname=current_schema()").Scan(&n); err != nil || n != want {
			t.Fatalf("tables %d want %d: %v", n, want, err)
		}
	}
	apply("833_resource_subscriptions.up")
	tables(10)
	apply("833_resource_subscriptions.down")
	tables(0)
	apply("833_resource_subscriptions.up")
	exec("INSERT INTO resource_cycle(workspace_id,issue_id,generation) VALUES(gen_random_uuid(),gen_random_uuid(),1)")
	for range 2 {
		apply("866_resource_cycle_workflow.up")
		var optional bool
		if err := conn.QueryRow(ctx, "SELECT workflow_id IS NULL FROM resource_cycle").Scan(&optional); err != nil || !optional {
			t.Fatalf("legacy cycle: %v", err)
		}
		apply("866_resource_cycle_workflow.down")
	}
	indexes := []string{"subscription_source", "binding_key", "binding_owner", "cycle_generation", "check_active"}
	for i, name := range indexes {
		apply(fmt.Sprintf("%d_resource_%s_idx.up", 834+i, name))
	}
	const insert = `INSERT INTO resource_subscription(workspace_id,repository,branch,directory,current_install_id,observed_commit)
 VALUES ($1,'https://example.invalid/repo','main','multica',gen_random_uuid(),'a')`
	a, b := uuid.New(), uuid.New()
	exec(insert, a)
	exec(insert, b)
	_, err = conn.Exec(ctx, insert, a)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23505" {
		t.Fatalf("duplicate accepted: %v", err)
	}
	for i := len(indexes) - 1; i >= 0; i-- {
		apply(fmt.Sprintf("%d_resource_%s_idx.down", 834+i, indexes[i]))
	}
	apply("833_resource_subscriptions.down")
	tables(0)
}
