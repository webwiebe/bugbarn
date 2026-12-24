package storage

import (
	"context"
	"database/sql"

	"go.opentelemetry.io/otel/codes"

	"github.com/wiebe-xyz/bugbarn/internal/tracing"
)

// beginWrite starts a transaction on the write connection. The pool holds one
// write connection, so the storage.write.wait span is the time this write
// queued behind other writes.
func (s *core) beginWrite(ctx context.Context) (*sql.Tx, error) {
	_, span := tracing.Tracer().Start(ctx, "storage.write.wait")
	defer span.End()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		span.SetStatus(codes.Error, err.Error())
	}
	return tx, err
}

// commitWrite commits tx under its own span, so a slow disk shows apart from
// the statements before it.
func commitWrite(ctx context.Context, tx *sql.Tx) error {
	_, span := tracing.Tracer().Start(ctx, "storage.write.commit")
	defer span.End()
	err := tx.Commit()
	if err != nil {
		span.SetStatus(codes.Error, err.Error())
	}
	return err
}
