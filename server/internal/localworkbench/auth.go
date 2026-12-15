package localworkbench

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"math/big"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/auth"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

const OwnerEmail = "owner@local.invalid"

// IssueCode delivers a challenge only to the container-local command caller.
// Existing HTTP verification owns attempt limits, consumption and session issuance.
func IssueCode(ctx context.Context, connection *pgx.Conn) (string, error) {
	tx, err := connection.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(174110, 1)"); err != nil {
		return "", err
	}
	queries := db.New(tx)
	latest, err := queries.GetLatestCodeByEmail(ctx, db.GetLatestCodeByEmailParams{Email: OwnerEmail, Purpose: auth.VerificationPurposeLogin})
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return "", err
	}
	if err == nil && !latest.Used && time.Since(latest.CreatedAt.Time) < time.Minute {
		return "", errors.New("a local sign-in challenge is already active; retry in one minute")
	}
	if err := queries.InvalidateActiveVerificationCodes(ctx, db.InvalidateActiveVerificationCodesParams{Email: OwnerEmail, Purpose: auth.VerificationPurposeLogin}); err != nil {
		return "", err
	}
	number, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return "", err
	}
	code := fmt.Sprintf("%06d", number.Int64())
	if _, err := queries.CreateVerificationCode(ctx, db.CreateVerificationCodeParams{
		Email: OwnerEmail, CodeHash: auth.HashVerificationCode(OwnerEmail, code),
		ExpiresAt: pgtype.Timestamptz{Time: time.Now().Add(time.Minute), Valid: true}, Purpose: auth.VerificationPurposeLogin,
	}); err != nil {
		return "", err
	}
	if err := tx.Commit(ctx); err != nil {
		return "", err
	}
	return code, nil
}
