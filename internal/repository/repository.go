package repository

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"vendor-payout/internal/domain"
)

// DBTX is satisfied by both the connection pool and a transaction,
// so every method below works either way.
type DBTX interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

type Repository struct {
	db   DBTX
	pool *pgxpool.Pool
}

func New(pool *pgxpool.Pool) *Repository {
	return &Repository{db: pool, pool: pool}
}

// WithTx runs fn inside one transaction: commit on success, rollback on any error.
func (r *Repository) WithTx(ctx context.Context, fn func(tx *Repository) error) error {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) // harmless after a successful commit
	if err := fn(&Repository{db: tx, pool: r.pool}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// ---------- shipments ----------

// InsertShipment returns true if inserted, false if shipment_id already existed.
func (r *Repository) InsertShipment(ctx context.Context, vendor, shipmentID string, delivered time.Time, weight string) (bool, error) {
	tag, err := r.db.Exec(ctx,
		`INSERT INTO shipments (shipment_id, vendor_code, delivered_at, weight_kg)
		 VALUES ($1, $2, $3, $4::text::numeric)
		 ON CONFLICT (shipment_id) DO NOTHING`,
		shipmentID, vendor, delivered, weight)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

type VendorAgg struct {
	VendorCode string
	Count      int
	Heavy      int
}

func (r *Repository) AggregateByVendor(ctx context.Context, start, end time.Time) ([]VendorAgg, error) {
	rows, err := r.db.Query(ctx,
		`SELECT vendor_code, COUNT(*), COUNT(*) FILTER (WHERE weight_kg > 5)
		 FROM shipments
		 WHERE delivered_at BETWEEN $1 AND $2
		 GROUP BY vendor_code
		 ORDER BY vendor_code`, start, end)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []VendorAgg
	for rows.Next() {
		var a VendorAgg
		if err := rows.Scan(&a.VendorCode, &a.Count, &a.Heavy); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// ---------- payouts ----------

const payoutCols = `public_id::text, vendor_code, week, shipment_count, gross, tds, net, status`

type scanner interface{ Scan(dest ...any) error }

func scanPayout(s scanner) (*domain.Payout, error) {
	var p domain.Payout
	var gross, tds, net int64
	var status string
	if err := s.Scan(&p.ID, &p.VendorCode, &p.Week, &p.ShipmentCount, &gross, &tds, &net, &status); err != nil {
		return nil, err
	}
	p.Gross, p.TDS, p.Net = domain.Paise(gross), domain.Paise(tds), domain.Paise(net)
	p.Status = domain.Status(status)
	return &p, nil
}

// UpsertDraftPayout inserts a payout, or updates it ONLY if it is still DRAFT.
// Approved/sent payouts are never overwritten.
func (r *Repository) UpsertDraftPayout(ctx context.Context, vendor, week string, count int, gross, tds, net int64) error {
	_, err := r.db.Exec(ctx,
		`INSERT INTO payouts (vendor_code, week, shipment_count, gross, tds, net)
		 VALUES ($1,$2,$3,$4,$5,$6)
		 ON CONFLICT (vendor_code, week) DO UPDATE
		 SET shipment_count = EXCLUDED.shipment_count,
		     gross = EXCLUDED.gross, tds = EXCLUDED.tds, net = EXCLUDED.net
		 WHERE payouts.status = 'DRAFT'`,
		vendor, week, count, gross, tds, net)
	return err
}

func (r *Repository) GetByPublicID(ctx context.Context, id string) (*domain.Payout, error) {
	p, err := scanPayout(r.db.QueryRow(ctx,
		`SELECT `+payoutCols+` FROM payouts WHERE public_id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, domain.ErrNotFound
	}
	return p, err
}

func (r *Repository) ListByWeek(ctx context.Context, week string, limit, offset int) ([]domain.Payout, error) {
	rows, err := r.db.Query(ctx,
		`SELECT `+payoutCols+` FROM payouts WHERE week = $1
		 ORDER BY vendor_code LIMIT $2 OFFSET $3`, week, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.Payout{}
	for rows.Next() {
		p, err := scanPayout(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *p)
	}
	return out, rows.Err()
}

func (r *Repository) CountByWeek(ctx context.Context, week string) (int, error) {
	var n int
	err := r.db.QueryRow(ctx, `SELECT COUNT(*) FROM payouts WHERE week = $1`, week).Scan(&n)
	return n, err
}

// Transition changes status only if the payout is currently in `from`.
// Returns false if no row matched. Doing check+update in ONE statement
// means two simultaneous requests can never both succeed.
func (r *Repository) Transition(ctx context.Context, id string, from, to domain.Status) (bool, error) {
	tag, err := r.db.Exec(ctx,
		`UPDATE payouts SET status = $1 WHERE public_id = $2 AND status = $3`,
		string(to), id, string(from))
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// ---------- idempotency (bonus) ----------

func (r *Repository) GetIdempotent(ctx context.Context, key string) ([]byte, bool, error) {
	var resp string
	err := r.db.QueryRow(ctx, `SELECT response::text FROM idempotency_keys WHERE key = $1`, key).Scan(&resp)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	return []byte(resp), err == nil, err
}

func (r *Repository) SaveIdempotent(ctx context.Context, key, publicID string, body []byte) error {
	_, err := r.db.Exec(ctx,
		`INSERT INTO idempotency_keys (key, public_id, response)
		 VALUES ($1, $2::uuid, $3::text::jsonb)`, key, publicID, string(body))
	return err
}
