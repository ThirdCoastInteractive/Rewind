package db

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
)

type transactionBeginner interface {
	Begin(context.Context) (pgx.Tx, error)
}

// BeginTransaction begins a transaction from a Queries handle backed by a pool.
func (q *Queries) BeginTransaction(ctx context.Context) (*Queries, pgx.Tx, error) {
	if q == nil || q.db == nil {
		return nil, nil, fmt.Errorf("database is required")
	}
	beginner, ok := q.db.(transactionBeginner)
	if !ok {
		return nil, nil, fmt.Errorf("queries are not backed by a transaction-capable connection")
	}
	tx, err := beginner.Begin(ctx)
	if err != nil {
		return nil, nil, err
	}
	return q.WithTx(tx), tx, nil
}
