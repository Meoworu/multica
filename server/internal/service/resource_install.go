package service

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"github.com/multica-ai/multica/server/internal/issueworkflow"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type ResourceObject struct {
	Roles       map[string]string    `json:"roles,omitempty"`
	StatusKeys  map[string]string    `json:"status_keys,omitempty"`
	Steps       []issueworkflow.Step `json:"steps,omitempty"`
	ID          pgtype.UUID          `json:"id"`
	Key         string               `json:"key"`
	Kind        string               `json:"kind"`
	Name        string               `json:"name"`
	FileDigests map[string]string    `json:"file_digests,omitempty"`
	Description *string              `json:"description,omitempty"`
	Version     string               `json:"version,omitempty"`
	Files       []string             `json:"files,omitempty"`
	Bindings    []string             `json:"bindings,omitempty"`
	Value       json.RawMessage      `json:"value,omitempty"`
}

func (p *ResourcePackage) SkillFiles(key string) map[string][]byte {
	files := map[string][]byte{}
	for path, b := range p.Files {
		if rel, ok := strings.CutPrefix(path, "skills/"+key+"/"); ok {
			files[rel] = b
		}
	}
	return files
}

// UpstreamObjects preserves the last declared limit across omitted releases.
// Only the binding inherits this value. The manifest and local edits stay separate.
func (p *ResourcePackage) UpstreamObjects(local LocalResourceState) ([]ResourceObject, error) {
	upstream := *p
	upstream.Agents = slices.Clone(p.Agents)
	for i, a := range upstream.Agents {
		prev, ok := local.Baseline["agent/"+a.Key]
		if !ok || a.MaxConcurrentTasks != 0 {
			continue
		}
		var old ResourceAgent
		if err := json.Unmarshal(prev.Value, &old); err != nil {
			return nil, err
		}
		upstream.Agents[i].MaxConcurrentTasks = old.MaxConcurrentTasks
	}
	return upstream.Objects(), nil
}

func (p *ResourcePackage) Objects() []ResourceObject {
	var result []ResourceObject
	for _, key := range slices.Sorted(maps.Keys(p.Skills)) {
		description := p.Skills[key]
		result = append(result, ResourceObject{Key: key, Description: &description, Kind: "skill", Name: key, Files: slices.Sorted(maps.Keys(p.SkillFiles(key)))})
	}
	for _, a := range p.Agents {
		v, _ := json.Marshal(a)
		result = append(result, ResourceObject{Key: a.Key, Kind: "agent", Name: a.Name, Bindings: a.Skills, Value: v})
	}
	for _, key := range slices.Sorted(maps.Keys(p.Workflows)) {
		w := p.Workflows[key]
		result = append(result, ResourceObject{Key: key, Kind: "workflow", Name: w.Name, Version: w.Version, Bindings: slices.Sorted(maps.Keys(w.Roles)), Value: w.Definition, Roles: maps.Clone(w.Roles), StatusKeys: maps.Clone(w.StatusKeys), Steps: slices.Clone(w.Resolved)})
	}
	for _, s := range p.Squads {
		v, _ := json.Marshal(s)
		links := squadLinks(s)
		result = append(result, ResourceObject{Key: s.Key, Kind: "squad", Name: s.Name, Bindings: links, Value: v})
	}
	return result
}

// RecordResourceInstall participates in the same transaction as the workspace objects.
func RecordResourceInstall(ctx context.Context, tx pgx.Tx, ws, sub, install pgtype.UUID, commit string, manifest []byte, p *ResourcePackage, objects, upstream []ResourceObject) error {
	upstream = slices.Clone(upstream)
	for i, obj := range objects {
		upstream[i].ID = obj.ID
		if obj.Kind == "workflow" {
			if p.Workflows[obj.Key].Preserved != nil {
				var previous ResourceObject
				if err := tx.QueryRow(ctx, "SELECT upstream FROM resource_binding WHERE workspace_id=$1 AND subscription_id=$2 AND kind='workflow' AND object_id=$3 AND package_key=$4", ws, sub, obj.ID, obj.Key).Scan(&previous); err != nil {
					return err
				}
				upstream[i].Steps = previous.Steps
				upstream[i].StatusKeys = previous.StatusKeys
			} else {
				upstream[i] = obj
			}
		}
		if obj.Kind == "skill" {
			// Retain the last upstream baseline even after the install snapshot is collected.
			upstream[i].FileDigests = map[string]string{}
			for _, path := range upstream[i].Files {
				upstream[i].FileDigests[path] = p.Manifest.Files["skills/"+obj.Key+"/"+path]
			}
		}
		tag, err := tx.Exec(ctx, `INSERT INTO resource_binding(workspace_id,subscription_id,kind,package_key,object_id,upstream)
 VALUES($1,$2,$3,$4,$5,$6)
 ON CONFLICT(workspace_id,subscription_id,kind,package_key) DO UPDATE SET upstream=EXCLUDED.upstream,withdrawn=false
 WHERE resource_binding.object_id=EXCLUDED.object_id`, ws, sub, obj.Kind, obj.Key, obj.ID, upstream[i])
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return pgx.ErrNoRows
		}
	}
	data, err := json.Marshal(objects)
	if err != nil {
		return err
	}
	snap, err := SaveResourceSnapshot(ctx, db.New(tx), ws, sub, install, p.Files, data)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO resource_install(id,workspace_id,subscription_id,git_commit,manifest_sha256,manifest,snapshot_id) VALUES($1,$2,$3,$4,$5,$6,$7)`, install, ws, sub, commit, resourceBlobDigest(manifest), manifest, snap)
	return err
}
