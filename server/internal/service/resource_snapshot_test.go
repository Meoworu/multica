package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/service/resourcetest"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestResourceSnapshotBlobIntegrity(t *testing.T) {
	raw := []byte{0, 255, 1, 13, 10}
	digest := resourceBlobDigest(raw)
	index := map[string]string{"a": digest, "b": digest}
	for _, rows := range [][]db.ListResourceBlobsRow{nil, {{Sha256: digest, Content: []byte("wrong")}}} {
		if _, err := resolveResourceBlobs(index, rows); err == nil {
			t.Fatal("missing or corrupted blob was accepted")
		}
	}
	files, err := resolveResourceBlobs(index, []db.ListResourceBlobsRow{{Sha256: digest, Content: raw}})
	if err != nil || !bytes.Equal(files["a"], raw) || !bytes.Equal(files["b"], raw) {
		t.Fatalf("deduplicated content: %v", err)
	}
}

func TestResourceSnapshotRoundTrip(t *testing.T) {
	ctx := t.Context()
	tx, err := sharedTestPool(t).Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	q := db.New(tx)
	id := func() pgtype.UUID { return pgtype.UUID{Bytes: uuid.New(), Valid: true} }
	ws, sub, install := id(), id(), id()
	files := map[string][]byte{"skills/a/file.bin": {0, 255, 1}, "skills/b/file.bin": {0, 255, 1}, "skills/a/empty": {}}
	var previous string
	var snapshot pgtype.UUID
	for _, bindings := range []string{`{"b":2,"a":1}`, `{ "a": 1, "b": 2 }`} {
		snapshot, err = SaveResourceSnapshot(ctx, q, ws, sub, install, files, json.RawMessage(bindings))
		if err != nil {
			t.Fatal(err)
		}
		var hash string
		if err := tx.QueryRow(ctx, "SELECT effective_sha256 FROM resource_snapshot WHERE workspace_id=$1 AND id=$2", ws, snapshot).Scan(&hash); err != nil {
			t.Fatal(err)
		}
		if previous != "" && hash != previous {
			t.Fatal("digest depends on key order")
		}
		previous = hash
	}
	var count int
	if err := tx.QueryRow(ctx, "SELECT count(*) FROM resource_blob WHERE workspace_id=$1", ws).Scan(&count); err != nil || count != 2 {
		t.Fatalf("blobs: %d, %v", count, err)
	}
	got, raw, err := LoadResourceSnapshot(ctx, q, ws, snapshot)
	if err != nil {
		t.Fatal(err)
	}
	var bindings map[string]int
	if json.Unmarshal(raw, &bindings) != nil || bindings["b"] != 2 || bindings["a"] != 1 {
		t.Fatalf("bindings: %s", raw)
	}
	for path, want := range files {
		if b, ok := got[path]; !ok || !bytes.Equal(b, want) {
			t.Fatalf("changed file %q", path)
		}
	}
	if _, _, err := LoadResourceSnapshot(ctx, q, id(), snapshot); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("cross-workspace read: %v", err)
	}
	if _, err := tx.Exec(ctx, "DELETE FROM resource_blob WHERE workspace_id=$1", ws); err != nil {
		t.Fatal(err)
	}
	if _, _, err := LoadResourceSnapshot(ctx, q, ws, snapshot); err == nil {
		t.Fatal("loaded incomplete snapshot")
	}
}

func TestResourceWorkflowSnapshot(t *testing.T) {
	f := resourcetest.Build(resourcetest.Analysis)
	var input []ResourceFile
	for k, b := range f.Files {
		input = append(input, ResourceFile{k, "100644", b})
	}
	p, err := ParseResourcePackage(f.Manifest, input)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	tx, err := sharedTestPool(t).Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	q := db.New(tx)
	id := func() pgtype.UUID { return pgtype.UUID{Bytes: uuid.New(), Valid: true} }
	ws := id()
	raw, err := json.Marshal(p.Objects())
	if err != nil {
		t.Fatal(err)
	}
	snap, err := SaveResourceSnapshot(ctx, q, ws, id(), id(), p.Files, raw)
	if err != nil {
		t.Fatal(err)
	}
	files, data, err := LoadResourceSnapshot(ctx, q, ws, snap)
	const path = "workflows/analysis-demo.json"
	var objects []ResourceObject
	if err != nil || !bytes.Equal(files[path], f.Files[path]) || json.Unmarshal(data, &objects) != nil {
		t.Fatalf("snapshot: %v", err)
	}
	var workflow ResourceObject
	for _, o := range objects {
		if o.Kind == "workflow" {
			workflow = o
		}
	}
	if len(workflow.Steps) != 5 || workflow.Steps[1].Handler.ID != "review" || workflow.StatusKeys["deliver"] != "deliver" || workflow.Roles["分析员"] != "analyst" {
		t.Fatal("lost workflow bindings")
	}
	digest := resourceBlobDigest(files[path])
	if _, err := resolveResourceBlobs(map[string]string{path: digest}, []db.ListResourceBlobsRow{{Sha256: digest, Content: []byte("{}")}}); !errors.Is(err, errInvalidResourceSnapshot) {
		t.Fatalf("tampered workflow: %v", err)
	}
}
