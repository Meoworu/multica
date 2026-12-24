package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/issueworkflow"
	"github.com/multica-ai/multica/server/internal/skill"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Empty denotes absence for digests and serialized fields.
func MergeResourceValue(base, local, next string, accept bool) (string, bool) {
	if base != "" && next == "" {
		if accept {
			return next, false
		}
		return local, true
	}
	return mergeResourceField(base, local, next, accept)
}

func mergeResourceField[T comparable](base, local, next T, accept bool) (T, bool) {
	switch {
	case next == base || local == next:
		return local, false
	case local == base || accept:
		return next, false
	default:
		return local, true
	}
}

func mergeResourceLimit(base, local, next int32, accept bool) (int32, bool) {
	if base == 0 {
		base = 1
	}
	if next == 0 {
		return local, false
	}
	return mergeResourceField(base, local, next, accept)
}

type LocalResourceState struct {
	Objects   []ResourceObject
	Files     map[string][]byte
	Baseline  map[string]ResourceObject
	Returning map[string]bool
	Hash      string
}

func objectKey(o ResourceObject) string { return o.Kind + "/" + o.Key }
func textBlob(b []byte) bool            { return utf8.Valid(b) && bytes.IndexByte(b, 0) < 0 }

// ResourceBindingError identifies an unavailable object without exposing SQL errors.
type ResourceBindingError string

func (e ResourceBindingError) Error() string { return "resource unavailable: " + string(e) }
func (e ResourceBindingError) Unwrap() error { return pgx.ErrNoRows }

func bindingError(o ResourceObject, err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ResourceBindingError(objectKey(o))
	}
	return err
}

// Read local objects in the same transaction used for activation or pinning.
// NOWAIT avoids reversing the lock order of concurrent editor transactions.
func ReadLocalResources(ctx context.Context, tx pgx.Tx, ws pgtype.UUID, current db.ResourceInstall, candidate *ResourcePackage) (LocalResourceState, error) {
	var l LocalResourceState
	q := db.New(tx)
	files, raw, err := LoadResourceSnapshot(ctx, q, ws, current.SnapshotID)
	if err != nil {
		return l, err
	}
	if err = json.Unmarshal(raw, &l.Objects); err != nil {
		return l, err
	}
	l.Files = files
	l.Baseline = map[string]ResourceObject{}
	// Do not expose withdrawn objects to task pinning. Only an explicit
	// update candidate may request reactivation of the exact old identity.
	l.Returning = map[string]bool{}
	returningIDs := []pgtype.UUID{}
	if candidate != nil {
		keys := map[string]bool{}
		for _, o := range candidate.Objects() {
			keys[objectKey(o)] = true
		}
		for _, o := range l.Objects {
			delete(keys, objectKey(o))
		}
		rows, err := tx.Query(ctx, `SELECT kind,package_key,object_id,upstream,
		 EXISTS (SELECT 1 FROM resource_binding live WHERE live.workspace_id=b.workspace_id AND live.kind=b.kind AND live.object_id=b.object_id AND NOT live.withdrawn)
		 FROM resource_binding b WHERE workspace_id=$1 AND subscription_id=$2 AND withdrawn ORDER BY kind,package_key FOR UPDATE OF b NOWAIT`, ws, current.SubscriptionID)
		if err != nil {
			return l, err
		}
		defer rows.Close()
		for rows.Next() {
			var kind, key string
			var id pgtype.UUID
			var old ResourceObject
			var owned bool
			if err := rows.Scan(&kind, &key, &id, &old, &owned); err != nil {
				return l, err
			}
			k := kind + "/" + key
			if !keys[k] {
				continue
			}
			if owned || old.ID != id || old.Kind != kind || old.Key != key {
				return l, ResourceBindingError(k)
			}
			l.Returning[k] = true
			returningIDs = append(returningIDs, id)
			old.FileDigests = nil
			l.Objects = append(l.Objects, old)
		}
		if err := rows.Err(); err != nil {
			return l, err
		}
	}
	for i := range l.Objects {
		o := &l.Objects[i]
		var upstream ResourceObject
		err = tx.QueryRow(ctx, `SELECT upstream FROM resource_binding WHERE workspace_id=$1 AND subscription_id=$2 AND kind=$3 AND package_key=$4 AND object_id=$5 AND withdrawn=$6`, ws, current.SubscriptionID, o.Kind, o.Key, o.ID, l.Returning[objectKey(*o)]).Scan(&upstream)
		if err != nil {
			return l, bindingError(*o, err)
		}
		l.Baseline[objectKey(*o)] = upstream
		switch o.Kind {
		case "skill":
			var name, content, description string
			err = tx.QueryRow(ctx, "SELECT name,content,description FROM skill WHERE workspace_id=$1 AND id=$2 FOR NO KEY UPDATE NOWAIT", ws, o.ID).Scan(&name, &content, &description)
			if err != nil {
				return l, bindingError(*o, err)
			}
			if name != o.Key {
				return l, ResourceBindingError(objectKey(*o))
			}
			o.Description = &description
			prefix := "skills/" + o.Key + "/"
			files[prefix+"SKILL.md"] = []byte(content)
			existing, err := q.ListSkillFiles(ctx, o.ID)
			if err != nil {
				return l, bindingError(*o, err)
			}
			local := map[string]string{}
			for _, f := range existing {
				local[f.Path] = f.Content
			}
			// Include upstream paths that were locally deleted at the last update.
			// A subsequent version restore may have brought one back.
			o.Files = slices.Clone(upstream.Files)
			for _, path := range o.Files {
				if path == "SKILL.md" {
					continue
				}
				if value, ok := local[path]; ok {
					files[prefix+path] = []byte(value)
				} else if textBlob(files[prefix+path]) {
					delete(files, prefix+path)
				}
			}
		case "agent":
			var a ResourceAgent
			if err = json.Unmarshal(o.Value, &a); err != nil {
				return l, bindingError(*o, err)
			}
			err = tx.QueryRow(ctx, `SELECT name,instructions,max_concurrent_tasks FROM agent WHERE workspace_id=$1 AND id=$2 AND archived_at IS NULL FOR NO KEY UPDATE NOWAIT`, ws, o.ID).Scan(&a.Name, &a.Instructions, &a.MaxConcurrentTasks)
			if err != nil {
				return l, bindingError(*o, err)
			}
			err = tx.QueryRow(ctx, `SELECT ARRAY(SELECT b.package_key FROM agent_skill l
 JOIN resource_binding b ON b.workspace_id=$1 AND b.subscription_id=$2 AND b.kind='skill' AND (NOT b.withdrawn OR b.object_id=ANY($4::uuid[])) AND b.object_id=l.skill_id
 WHERE l.agent_id=$3 AND l.enabled ORDER BY b.package_key)`, ws, current.SubscriptionID, o.ID, returningIDs).Scan(&a.Skills)
			if err != nil {
				return l, bindingError(*o, err)
			}
			o.Bindings = a.Skills
			o.Name = a.Name
			o.Value, _ = json.Marshal(a)
		case "squad":
			var s ResourceSquad
			if err = json.Unmarshal(o.Value, &s); err != nil {
				return l, bindingError(*o, err)
			}
			err = tx.QueryRow(ctx, `SELECT name,description,instructions,handoff_mode FROM squad WHERE workspace_id=$1 AND id=$2 AND archived_at IS NULL FOR NO KEY UPDATE NOWAIT`, ws, o.ID).Scan(&s.Name, &s.Description, &s.Instructions, &s.Handoff)
			if err != nil {
				return l, bindingError(*o, err)
			}
			err = tx.QueryRow(ctx, `SELECT b.package_key FROM squad s JOIN resource_binding b ON b.workspace_id=s.workspace_id AND b.subscription_id=$2 AND b.kind='agent' AND (NOT b.withdrawn OR b.object_id=ANY($4::uuid[])) AND b.object_id=s.leader_id WHERE s.workspace_id=$1 AND s.id=$3`, ws, current.SubscriptionID, o.ID, returningIDs).Scan(&s.Leader)
			if err != nil {
				return l, bindingError(*o, err)
			}
			rows, err := tx.Query(ctx, `SELECT b.package_key,m.role FROM squad_member m JOIN resource_binding b ON b.workspace_id=$1 AND b.subscription_id=$2 AND b.kind='agent' AND (NOT b.withdrawn OR b.object_id=ANY($4::uuid[])) AND b.object_id=m.member_id WHERE m.squad_id=$3 AND m.member_type='agent' ORDER BY b.package_key`, ws, current.SubscriptionID, o.ID, returningIDs)
			if err != nil {
				return l, bindingError(*o, err)
			}
			s.Members, err = pgx.CollectRows(rows, pgx.RowToStructByPos[ResourceMember])
			if err != nil {
				return l, bindingError(*o, err)
			}
			o.Bindings = squadLinks(s)
			o.Name = s.Name
			o.Value, _ = json.Marshal(s)
		case "workflow":
			if len(upstream.Steps) == 0 {
				return l, ResourceBindingError(objectKey(*o))
			}
			var raw []byte
			var description string
			if err = tx.QueryRow(ctx, "SELECT name,steps,description FROM issue_workflow WHERE workspace_id=$1 AND id=$2 AND NOT is_default FOR NO KEY UPDATE NOWAIT", ws, o.ID).Scan(&o.Name, &raw, &description); err != nil {
				return l, bindingError(*o, err)
			}
			o.Description = &description
			o.Steps, err = issueworkflow.DecodeSteps(raw)
			if err != nil {
				return l, err
			}
		}
	}
	b, err := json.Marshal(l)
	if err != nil {
		return l, err
	}
	l.Hash = ResourceDigest(b)
	return l, nil
}

func RefreshResourceSnapshot(ctx context.Context, tx pgx.Tx, ws, sub pgtype.UUID) (pgtype.UUID, error) {
	q := db.New(tx)
	current, err := q.ResourceCurrentInstall(ctx, db.ResourceCurrentInstallParams{WorkspaceID: ws, ID: sub})
	if err != nil {
		return pgtype.UUID{}, err
	}
	local, err := ReadLocalResources(ctx, tx, ws, current, nil)
	if err != nil {
		return pgtype.UUID{}, err
	}
	for i, o := range local.Objects {
		if o.Kind == "skill" {
			local.Objects[i].Files = slices.DeleteFunc(o.Files, func(path string) bool { _, ok := local.Files["skills/"+o.Key+"/"+path]; return !ok })
		}
	}
	raw, err := json.Marshal(local.Objects)
	if err != nil {
		return pgtype.UUID{}, err
	}
	digest := map[string]string{}
	for k, v := range local.Files {
		digest[k] = ResourceDigest(v)
	}
	var found pgtype.UUID
	err = tx.QueryRow(ctx, `SELECT id FROM resource_snapshot WHERE workspace_id=$1 AND subscription_id=$2 AND base_install_id=$3 AND resources->'files'=$4::jsonb AND resources->'bindings'=$5::jsonb LIMIT 1`, ws, sub, current.ID, digest, raw).Scan(&found)
	if !errors.Is(err, pgx.ErrNoRows) {
		return found, err
	}
	return SaveResourceSnapshot(ctx, q, ws, sub, current.ID, local.Files, raw)
}

func (l LocalResourceState) Merge(ctx context.Context, tx pgx.Tx, ws pgtype.UUID, current db.ResourceInstall, p *ResourcePackage, accept bool) ([]string, error) {
	var base ResourceManifest
	if err := json.Unmarshal(current.Manifest, &base); err != nil {
		return nil, err
	}
	changes := []string{}
	for key := range l.Returning {
		changes = append(changes, "restore/"+key)
		o := l.Baseline[key]
		if o.Kind != "skill" {
			continue
		}
		for _, rel := range o.Files {
			path := "skills/" + o.Key + "/" + rel
			if hash := o.FileDigests[rel]; hash != "" {
				// Binary files are stored only in snapshots. A restored package
				// supplies them again when the previous snapshot is gone.
				if _, exists := l.Files[path]; !exists && !textBlob(p.Files[path]) {
					continue
				}
				base.Files[path] = hash
			}
		}
	}
	keys := maps.Clone(base.Files)
	maps.Copy(keys, p.Manifest.Files)
	for path := range keys {
		if !strings.HasPrefix(path, "skills/") {
			continue
		}
		local, ok := l.Files[path]
		hash := ""
		if ok {
			hash = ResourceDigest(local)
		}
		upstream := p.Manifest.Files[path]
		merged, conflict := MergeResourceValue(base.Files[path], hash, upstream, accept)
		if conflict {
			changes = append(changes, path)
		}
		if merged == "" {
			delete(p.Files, path)
		} else if merged == hash {
			p.Files[path] = local
		}
		if base.Files[path] == "" && upstream != "" {
			parts := strings.SplitN(path, "/", 3)
			var reserved bool
			err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM skill_file f JOIN skill s ON s.id=f.skill_id WHERE s.workspace_id=$1 AND s.name=$2 AND f.path=$3)`, ws, parts[1], parts[2]).Scan(&reserved)
			if err != nil {
				return nil, err
			}
			if reserved {
				return nil, pgx.ErrNoRows
			}
		}
	}
	for k := range p.Skills {
		name, _ := skill.ParseSkillFrontmatter(string(p.Files["skills/"+k+"/SKILL.md"]))
		if name != k {
			return nil, pgx.ErrNoRows
		}
	}
	next := map[string]bool{}
	for _, o := range p.Objects() {
		next[objectKey(o)] = true
	}
	for _, o := range l.Objects {
		key := objectKey(o)
		if !next[key] {
			if !accept {
				changes = append(changes, key)
			}
			continue
		}
		field := func(label, b, v, n string) string {
			if v == b || v == n {
				return n
			}
			if n == b {
				return v
			}
			if !accept {
				changes = append(changes, key+"/"+label)
				return v
			}
			return n
		}
		links := func(label string, b, v, n map[string]string) map[string]string {
			result := maps.Clone(n)
			for k := range b {
				if _, ok := n[k]; !ok && !accept {
					changes = append(changes, key+"/"+label+"/"+k)
				}
			}
			for k := range v {
				if _, was := b[k]; !was {
					if _, exists := n[k]; !exists {
						result[k] = v[k]
					}
				}
			}
			for k, nv := range n {
				bv, was := b[k]
				vv, exists := v[k]
				if was && !exists {
					if nv == bv || !accept {
						delete(result, k)
					}
					if nv != bv && !accept {
						changes = append(changes, key+"/"+label+"/"+k)
					}
				} else if exists {
					result[k] = field(label+"/"+k, bv, vv, nv)
				}
			}
			return result
		}
		switch o.Kind {
		case "workflow":
			base := l.Baseline[key]
			w := p.Workflows[o.Key]
			if base.Name != o.Name || !slices.Equal(base.Steps, o.Steps) {
				// Compare the package definition after resolving agent keys. A
				// version bump or JSON formatting change alone is not an edit.
				var prior ResourceWorkflow
				if json.Unmarshal(base.Value, &prior) != nil {
					return nil, pgx.ErrNoRows
				}
				prior.StatusKeys = map[string]string{}
				if prior.resolveSteps(base.Roles) && prior.Name == w.Name && slices.Equal(prior.Resolved, w.Resolved) && sameResourceStatuses(prior.Steps, w.Steps) {
					w.Preserved = &o
					p.Workflows[o.Key] = w
				} else if !accept {
					changes = append(changes, key+"/steps")
				}
			}
		case "skill":
			baseDesc := l.Baseline[key].Description
			if baseDesc != nil {
				p.Skills[o.Key] = field("description", *baseDesc, *o.Description, p.Skills[o.Key])
			} else if *o.Description != p.Skills[o.Key] {
				// Pre-description installations have no independent field baseline.
				if base.Files["skills/"+o.Key+"/SKILL.md"] == p.Manifest.Files["skills/"+o.Key+"/SKILL.md"] {
					p.Skills[o.Key] = *o.Description
				} else if !accept {
					changes = append(changes, key+"/description")
				}
			}
		case "agent":
			var b, v ResourceAgent
			if json.Unmarshal(l.Baseline[key].Value, &b) != nil || json.Unmarshal(o.Value, &v) != nil {
				return nil, pgx.ErrNoRows
			}
			for i := range p.Agents {
				a := &p.Agents[i]
				if a.Key == o.Key {
					limit, conflict := mergeResourceLimit(b.MaxConcurrentTasks, v.MaxConcurrentTasks, a.MaxConcurrentTasks, accept)
					if conflict {
						changes = append(changes, fmt.Sprintf("%s/max_concurrent_tasks · %d → %d", key, v.MaxConcurrentTasks, a.MaxConcurrentTasks))
					}
					a.MaxConcurrentTasks = limit
					merged := links("skills", skillSet(b), skillSet(v), skillSet(*a))
					a.Skills = slices.Sorted(maps.Keys(merged))
					for _, k := range a.Skills {
						if _, ok := p.Skills[k]; !ok {
							return nil, ResourcePathError("agents.json")
						}
					}
					a.Instructions = field("instructions", b.Instructions, v.Instructions, a.Instructions)
					a.Name = field("name", b.Name, v.Name, a.Name)
				}
			}
		case "squad":
			var b, v ResourceSquad
			if json.Unmarshal(l.Baseline[key].Value, &b) != nil || json.Unmarshal(o.Value, &v) != nil {
				return nil, pgx.ErrNoRows
			}
			for i := range p.Squads {
				s := &p.Squads[i]
				if s.Key == o.Key {
					if b.Leader != s.Leader && !accept {
						changes = append(changes, key+"/leader")
					}
					s.Leader = field("leader", b.Leader, v.Leader, s.Leader)
					merged := links("members", memberRoles(b), memberRoles(v), memberRoles(*s))
					s.Members = nil
					if !next["agent/"+s.Leader] {
						return nil, ResourcePathError("squads.json")
					}
					for _, k := range slices.Sorted(maps.Keys(merged)) {
						if !next["agent/"+k] {
							return nil, ResourcePathError("squads.json")
						}
						s.Members = append(s.Members, ResourceMember{Key: k, Role: merged[k]})
					}
					for _, k := range p.Workflows[s.Workflow].Roles {
						if _, ok := merged[k]; !ok && k != s.Leader {
							return nil, ResourcePathError("squads.json")
						}
					}
					s.Instructions = field("instructions", b.Instructions, v.Instructions, s.Instructions)
					s.Description = field("description", b.Description, v.Description, s.Description)
					s.Name = field("name", b.Name, v.Name, s.Name)
					s.Handoff = field("handoff_mode", b.Handoff, v.Handoff, s.Handoff)
				}
			}
		}
	}
	names := map[string]bool{}
	for _, a := range p.Agents {
		if names[a.Name] {
			return nil, ResourcePathError("agents.json")
		}
		names[a.Name] = true
	}
	slices.Sort(changes)
	return slices.Compact(changes), nil
}

func skillSet(a ResourceAgent) map[string]string {
	out := map[string]string{}
	for _, k := range a.Skills {
		out[k] = "enabled"
	}
	return out
}
func memberRoles(s ResourceSquad) map[string]string {
	out := map[string]string{s.Leader: "leader"}
	for _, m := range s.Members {
		out[m.Key] = m.Role
	}
	return out
}
func squadLinks(s ResourceSquad) []string {
	links := []string{s.Leader}
	for _, m := range s.Members {
		if m.Key != s.Leader {
			links = append(links, m.Key)
		}
	}
	if s.Workflow != "" {
		links = append(links, s.Workflow)
	}
	return links
}

func sameResourceStatuses(a, b []ResourceStep) bool {
	return slices.EqualFunc(a, b, func(x, y ResourceStep) bool {
		if x.NewStatus == nil || y.NewStatus == nil {
			return x.NewStatus == y.NewStatus
		}
		return *x.NewStatus == *y.NewStatus
	})
}
