package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/skill"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

var errInvalidResourceSnapshot = errors.New("invalid resource snapshot")

type resourceSnapshotIndex struct {
	Files    map[string]string `json:"files"`
	Bindings json.RawMessage   `json:"bindings"`
}

func resourceBlobDigest(content []byte) string {
	h := sha256.Sum256(content)
	return hex.EncodeToString(h[:])
}

// SaveResourceSnapshot uses the caller's installation transaction. Store one
// copy per digest and acquire conflicting blob rows in a consistent order.
func SaveResourceSnapshot(ctx context.Context, q *db.Queries, workspaceID, subscriptionID, installID pgtype.UUID, files map[string][]byte, bindings json.RawMessage) (pgtype.UUID, error) {
	index := resourceSnapshotIndex{Files: make(map[string]string, len(files)), Bindings: bindings}
	blobs := make(map[string][]byte, len(files))
	for path, content := range files {
		if !utf8.ValidString(path) || !skill.IsSafeFilePath(path) {
			return pgtype.UUID{}, errors.New("invalid resource snapshot path")
		}
		digest := resourceBlobDigest(content)
		index.Files[path] = digest
		if content == nil {
			content = []byte{}
		}
		blobs[digest] = content
	}
	encoded, err := json.Marshal(index)
	if err != nil {
		return pgtype.UUID{}, err
	}
	digests := slices.Sorted(maps.Keys(blobs))
	contents := make([][]byte, len(digests))
	for i, digest := range digests {
		contents[i] = blobs[digest]
	}
	if err := q.StoreResourceBlobs(ctx, db.StoreResourceBlobsParams{WorkspaceID: workspaceID, Digests: digests, Contents: contents}); err != nil {
		return pgtype.UUID{}, err
	}
	return q.CreateResourceSnapshot(ctx, db.CreateResourceSnapshotParams{
		WorkspaceID: workspaceID, SubscriptionID: subscriptionID, BaseInstallID: installID, Resources: encoded,
	})
}

// LoadResourceSnapshot returns only complete, verified files. PostgreSQL hashes
// the same JSONB text representation that pgx returns for the resources column.
func LoadResourceSnapshot(ctx context.Context, q *db.Queries, workspaceID, snapshotID pgtype.UUID) (map[string][]byte, json.RawMessage, error) {
	row, err := q.ReadResourceSnapshot(ctx, db.ReadResourceSnapshotParams{WorkspaceID: workspaceID, ID: snapshotID})
	if err != nil {
		return nil, nil, err
	}
	var index resourceSnapshotIndex
	if resourceBlobDigest(row.Resources) != row.EffectiveSha256 || json.Unmarshal(row.Resources, &index) != nil || index.Files == nil {
		return nil, nil, errInvalidResourceSnapshot
	}
	rows, err := q.ListResourceBlobs(ctx, db.ListResourceBlobsParams{WorkspaceID: workspaceID, Digests: slices.Collect(maps.Values(index.Files))})
	if err != nil {
		return nil, nil, err
	}
	files, err := resolveResourceBlobs(index.Files, rows)
	if err != nil {
		return nil, nil, err
	}
	return files, index.Bindings, nil
}

func resolveResourceBlobs(index map[string]string, rows []db.ListResourceBlobsRow) (map[string][]byte, error) {
	blobs := make(map[string][]byte, len(rows))
	for _, row := range rows {
		if resourceBlobDigest(row.Content) == row.Sha256 {
			blobs[row.Sha256] = row.Content
		}
	}
	files := make(map[string][]byte, len(index))
	for path, digest := range index {
		if !skill.IsSafeFilePath(path) {
			return nil, fmt.Errorf("%w: invalid resource snapshot path", errInvalidResourceSnapshot)
		}
		content, ok := blobs[digest]
		if !ok {
			return nil, fmt.Errorf("%w: resource unavailable in the pinned snapshot: %s", errInvalidResourceSnapshot, path)
		}
		files[path] = bytes.Clone(content)
	}
	return files, nil
}
