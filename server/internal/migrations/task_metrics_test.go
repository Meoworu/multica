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
