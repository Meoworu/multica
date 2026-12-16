package handler

import (
	"github.com/jackc/pgx/v5/pgtype"
	"os"
)

var demandPreviewBuild bool

func demandPreview(ws pgtype.UUID) bool {
	return demandPreviewBuild && ws.Valid && os.Getenv("MULTICA_DEMAND_PREVIEW") == "1" && os.Getenv("MULTICA_DEMAND_WORKSPACE_ID") == uuidToString(ws)
}

func trustedDemandRepository(ws pgtype.UUID, repo string) bool {
	return repo != "" && demandPreview(ws) && repo == os.Getenv("MULTICA_DEMAND_REPOSITORY")
}
