package calendar

import (
	"context"

	"github.com/jackc/pgx/v5"
)

func (s *Service) row(ctx context.Context, q string, args ...any) pgx.Row {
	return s.db.QueryRow(ctx, q, args...)
}

func (s *Service) query(ctx context.Context, q string, args ...any) (pgx.Rows, error) {
	return s.db.Query(ctx, q, args...)
}

func (s *Service) exec(ctx context.Context, q string, args ...any) error {
	_, err := s.db.Exec(ctx, q, args...)
	return err
}

func (s *Service) begin(ctx context.Context) (pgx.Tx, error) {
	return s.db.Begin(ctx)
}

func txRow(ctx context.Context, tx pgx.Tx, q string, args ...any) pgx.Row {
	return tx.QueryRow(ctx, q, args...)
}

func txQuery(ctx context.Context, tx pgx.Tx, q string, args ...any) (pgx.Rows, error) {
	return tx.Query(ctx, q, args...)
}

func txExec(ctx context.Context, tx pgx.Tx, q string, args ...any) error {
	_, err := tx.Exec(ctx, q, args...)
	return err
}
