package api

import (
	"context"
	"database/sql"
	"errors"

	"github.com/jackc/pgx/v5/pgconn"
)

type PGRepo struct {
	db *sql.DB
}

func NewPGRepo(db *sql.DB) *PGRepo { return &PGRepo{db: db} }

func (p *PGRepo) Ping(ctx context.Context) error { return p.db.PingContext(ctx) }

type sqlExecer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

type rowQuerier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// rowLock is appended to a SELECT to choose whether it locks the row it reads.
type rowLock string

const (
	noRowLock     rowLock = ""
	rowLockUpdate rowLock = " FOR UPDATE"
)

func isUniqueViolation(err error) bool { return hasSQLState(err, "23505") }

// isInvalidText reports text PostgreSQL cannot store: a NUL character or bytes that are not UTF-8.
func isInvalidText(err error) bool { return hasSQLState(err, "22021") || hasSQLState(err, "22P05") }

func hasSQLState(err error, code string) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == code
}
