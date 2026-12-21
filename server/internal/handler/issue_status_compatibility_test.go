package handler

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/issuestatus"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Pin the local status keys independently of the production catalog.
var localStatusBuckets = []string{
	"backlog", "todo", "in_progress", "in_review", "awaiting_confirmation",
	"pending_self_test", "blocked", "done", "cancelled",
}

// Historical storage matrices are exercised by TestStatusCategoryContractUpgradePaths.
// API assertions here run against the fully migrated production schema.
func TestStatusCompatibilityContractedStorageGroupsAndPagination(t *testing.T) {
	for _, storage := range []string{"contracted"} {
		t.Run(storage, func(t *testing.T) {
			project := dbfx.Insert(t, "project", testutil.Cols{"workspace_id": testWorkspaceID, "title": "Compatibility " + storage})
			suffix := uuid.NewString()[:8]
			expectedWire := map[string]string{}
			expectedLifecycle := map[string]string{}
			for i, builtin := range localStatusBuckets {
				category, _ := issuestatus.CategoryForBehavior(builtin)
				stored := category
				key := fmt.Sprintf("compat_%s_%d", suffix, i)
				cols := testutil.Cols{"workspace_id": testWorkspaceID, "key": key, "name": key, "category": stored, "color": "#123456"}
				if builtin == "cancelled" {
					cols["archived_at"] = testutil.Raw("now()")
				}
				dbfx.Insert(t, "issue_status", cols)
				expectedWire[builtin] = builtin
				expectedWire[key] = issuestatus.WireCategory(key, category)
				for _, status := range []string{key, builtin} {
					dbfx.Issue(t, status, testutil.Cols{"status": status, "project_id": project})
					expectedLifecycle[status] = category
				}
				keys, err := issuestatus.ExpandCategories(context.Background(), testHandler.Queries, parseUUID(testWorkspaceID), []string{category})
				if err != nil || !slices.Contains(keys, key) {
					t.Fatalf("category filter dropped %s: %v, %v", key, keys, err)
				}
			}
			query := statusCategoryQuery(project)
			for _, spec := range []issueTableGroupSpec{
				{Kind: "status_category"},
				{Kind: "compound", Primary: "project", Secondary: "status_category"},
				{Kind: "status_category", CategoryFormat: "lifecycle"},
				{Kind: "compound", Primary: "project", Secondary: "status_category", CategoryFormat: "lifecycle"},
				{Kind: "status"},
			} {
				t.Run(spec.Kind+"/"+spec.CategoryFormat, func(t *testing.T) {
					var groups issueTableGroupsResponse
					testutil.Call(t, testHandler.ListIssueTableGroups, newRequest(http.MethodPost, "/api/issues/table/groups", issueTableGroupsRequest{
						Query: query, Group: spec, Page: issueTablePageRequest{Limit: 100},
					})).Want(http.StatusOK).JSON(&groups)
					if groups.Total != int64(len(expectedWire)) {
						t.Fatalf("total=%d, want %d", groups.Total, len(expectedWire))
					}
					cells := groups.Groups
					if spec.Kind == "compound" {
						if len(cells) != 1 {
							t.Fatalf("lanes=%d", len(cells))
						}
						cells = cells[0].SecondaryGroups
					}
					seen := map[string]bool{}
					for _, cell := range cells {
						legacy := spec.Kind != "status" && spec.CategoryFormat == ""
						if legacy && !slices.Contains(localStatusBuckets, cell.Value.Status) {
							t.Fatalf("unexpected status bucket %q", cell.Value.Status)
						}
						var cursor *string
						var count int64
						for page := 0; page < 20; page++ {
							var rows issueTableRowsResponse
							testutil.Call(t, testHandler.ListIssueTableRows, newRequest(http.MethodPost, "/api/issues/table/rows", issueTableRowsRequest{
								Query: query, Group: spec, GroupKey: &cell.Key, Page: issueTablePageRequest{Limit: 1, Cursor: cursor},
							})).Want(http.StatusOK).JSON(&rows)
							for _, row := range rows.Rows {
								status := row.Issue.Status
								if seen[status] {
									t.Fatalf("duplicate paged card: %s", status)
								}
								seen[status] = true
								want := status
								if legacy {
									want = expectedWire[status]
								} else if spec.Kind != "status" {
									want = expectedLifecycle[status]
								}
								if cell.Value.Status != want {
									t.Fatalf("card %s belongs to %s, got %s", status, want, cell.Value.Status)
								}
								if row.Issue.StatusCategory != expectedWire[status] {
									t.Fatalf("row category drift for %s: %s", status, row.Issue.StatusCategory)
								}
								count++
							}
							cursor = rows.NextCursor
							if cursor == nil {
								break
							}
							if page == 19 {
								t.Fatal("pagination did not terminate")
							}
						}
						if count != cell.Count {
							t.Fatalf("bucket %s: header=%d rows=%d", cell.Value.Status, cell.Count, count)
						}
					}
					if len(seen) != len(expectedWire) {
						t.Fatalf("visible cards=%d, want %d", len(seen), len(expectedWire))
					}
				})
			}
			// Each built-in review and acceptance bucket must keep its own card.
			for _, bucket := range []string{"in_review", "awaiting_confirmation", "pending_self_test"} {
				var filtered issueTableGroupsResponse
				testutil.Call(t, testHandler.ListIssueTableGroups, newRequest(http.MethodPost, "/api/issues/table/groups", issueTableGroupsRequest{
					Query: query, Group: issueTableGroupSpec{Kind: "compound", Primary: "project", Secondary: "status_category", SecondaryValues: []string{bucket}}, Page: issueTablePageRequest{Limit: 1},
				})).Want(http.StatusOK).JSON(&filtered)
				if filtered.Total != 1 {
					t.Fatalf("visible %s cards=%d, want 1", bucket, filtered.Total)
				}
			}
		})
	}
}

func TestStatusCompatibilityCatalogWritesAndTenantIsolation(t *testing.T) {
	ctx := context.Background()
	key := "legacy_" + uuid.NewString()[:8]
	id := dbfx.Insert(t, "issue_status", testutil.Cols{"workspace_id": testWorkspaceID, "key": key, "name": key, "category": "started", "color": "#123456", "position": 99999})
	// Position allocation and old API inputs share the contracted lifecycle.
	created, err := testHandler.Queries.CreateIssueStatusEntry(ctx, db.CreateIssueStatusEntryParams{
		WorkspaceID: parseUUID(testWorkspaceID), Key: key + "_new", Name: "New", Category: "started", Color: "#123456",
	})
	if err != nil {
		t.Fatal(err)
	}
	dbfx.Cleanup(t, "DELETE FROM issue_status WHERE id=$1", created.ID)
	if created.Position != 100000 {
		t.Fatalf("new position=%v, want 100000", created.Position)
	}
	catalog, err := testHandler.Queries.ListIssueStatusEntries(ctx, db.ListIssueStatusEntriesParams{WorkspaceID: parseUUID(testWorkspaceID)})
	if err != nil {
		t.Fatal(err)
	}
	ids := []string{}
	for _, entry := range catalog {
		if entry.Category == "started" && !entry.IsSystem {
			ids = append(ids, uuid.UUID(entry.ID.Bytes).String())
		}
	}
	testutil.Call(t, testHandler.ReorderIssueStatuses, newRequest(http.MethodPost, "/api/issue-statuses/reorder", ReorderIssueStatusesRequest{Category: "in_review", IDs: ids})).Want(http.StatusOK)
	var stored string
	dbfx.QueryRow(t, "SELECT category FROM issue_status WHERE id=$1", id).Scan(&stored)
	if stored != "started" {
		t.Fatalf("reorder changed lifecycle category %s", stored)
	}
	foreign := dbfx.Workspace(t, "Other", "compat-"+uuid.NewString()[:8])
	foreignKey := "foreign_" + uuid.NewString()[:8]
	dbfx.Insert(t, "issue_status", testutil.Cols{"workspace_id": foreign, "key": foreignKey, "name": "Foreign", "category": "closed", "color": "#123456"})
	keys, err := issuestatus.ExpandCategories(ctx, testHandler.Queries, parseUUID(testWorkspaceID), []string{"closed"})
	if err != nil || slices.Contains(keys, foreignKey) {
		t.Fatalf("cross-workspace filter expansion: %v, %v", keys, err)
	}
	if got := issuestatus.Effective(ctx, testHandler.Queries, parseUUID(testWorkspaceID), foreignKey); got != foreignKey {
		t.Fatalf("cross-workspace terminal behavior: %s", got)
	}
}

func TestStatusCompatibilityGCAfterContract(t *testing.T) {
	for _, builtin := range localStatusBuckets {
		category, _ := issuestatus.CategoryForBehavior(builtin)
		for _, stored := range []string{category} {
			t.Run(builtin+"/"+stored, func(t *testing.T) {
				key := "gc_" + uuid.NewString()[:8]
				dbfx.Insert(t, "issue_status", testutil.Cols{"workspace_id": testWorkspaceID, "key": key, "name": key, "category": stored, "color": "#123456"})
				id := dbfx.Issue(t, key, testutil.Cols{"status": key})
				type result struct {
					Status   string `json:"status"`
					Category string `json:"category"`
				}
				check := func(got result) {
					t.Helper()
					if got.Status != issuestatus.WireCategory(key, category) || got.Category != category {
						t.Fatalf("GC wire=%+v for stored %s", got, stored)
					}
				}
				var single result
				req := withURLParam(newOwnerDaemonRequest("GET", "/api/daemon/issues/"+id+"/gc-check", nil), "issueId", id)
				testutil.Call(t, testHandler.GetIssueGCCheck, req).Want(http.StatusOK).JSON(&single)
				check(single)
				var batch struct {
					Issues []result `json:"issues"`
				}
				req = withURLParam(newOwnerDaemonRequest("POST", "/api/daemon/workspaces/"+testWorkspaceID+"/issues/gc-check", map[string]any{"issue_ids": []string{id}}), "workspaceId", testWorkspaceID)
				testutil.Call(t, testHandler.BatchIssueGCCheck, req).Want(http.StatusOK).JSON(&batch)
				if len(batch.Issues) != 1 {
					t.Fatalf("GC results=%d", len(batch.Issues))
				}
				check(batch.Issues[0])
			})
		}
	}
}

func TestStatusCompatibilityCursorRejectsDifferentCategoryFormat(t *testing.T) {
	project, _ := seedStatusCategoryFixture(t)
	key := "status_category:in_progress"
	request := issueTableRowsRequest{Query: statusCategoryQuery(project), Group: issueTableGroupSpec{Kind: "status_category"}, GroupKey: &key, Page: issueTablePageRequest{Limit: 1}}
	var rows issueTableRowsResponse
	testutil.Call(t, testHandler.ListIssueTableRows, newRequest(http.MethodPost, "/api/issues/table/rows", request)).Want(http.StatusOK).JSON(&rows)
	if rows.NextCursor == nil {
		t.Fatal("expected a second legacy page")
	}
	request.Page.Cursor = rows.NextCursor
	request.Group.CategoryFormat = "lifecycle"
	testutil.Call(t, testHandler.ListIssueTableRows, newRequest(http.MethodPost, "/api/issues/table/rows", request)).Want(http.StatusConflict)
}

func TestStatusCompatibilityParentLaneUsesExpandedVisibleKeys(t *testing.T) {
	project := dbfx.Insert(t, "project", testutil.Cols{"workspace_id": testWorkspaceID, "title": "Category parent lane"})
	key := "child_" + uuid.NewString()[:8]
	dbfx.Insert(t, "issue_status", testutil.Cols{"workspace_id": testWorkspaceID, "key": key, "name": key, "category": "started", "color": "#123456"})
	parent := dbfx.Issue(t, "Parent", testutil.Cols{"project_id": project, "status": "in_progress"})
	dbfx.Issue(t, "Child", testutil.Cols{"project_id": project, "status": key, "parent_issue_id": parent})
	group := issueTableGroupSpec{Kind: "compound", Primary: "parent", Secondary: "status_category", SecondaryValues: []string{"in_progress"}}
	var groups issueTableGroupsResponse
	testutil.Call(t, testHandler.ListIssueTableGroups, newRequest(http.MethodPost, "/api/issues/table/groups", issueTableGroupsRequest{Query: statusCategoryQuery(project), Group: group, Page: issueTablePageRequest{Limit: 10}})).Want(http.StatusOK).JSON(&groups)
	if groups.Total != 1 || len(groups.Groups) != 1 || groups.Groups[0].Key != "parent:"+parent {
		t.Fatalf("visible parent groups = %+v", groups)
	}
	noParent := compoundCellGroupKey("parent:none", "in_progress", true)
	var rows issueTableRowsResponse
	testutil.Call(t, testHandler.ListIssueTableRows, newRequest(http.MethodPost, "/api/issues/table/rows", issueTableRowsRequest{Query: statusCategoryQuery(project), Group: group, GroupKey: &noParent, Page: issueTablePageRequest{Limit: 10}})).Want(http.StatusOK).JSON(&rows)
	if len(rows.Rows) != 0 {
		t.Fatalf("promoted parent duplicated in No parent: %+v", rows.Rows)
	}
}
