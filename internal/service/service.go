package service

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"vendor-payout/internal/domain"
	"vendor-payout/internal/repository"
)

type Service struct {
	repo *repository.Repository
}

func New(repo *repository.Repository) *Service { return &Service{repo: repo} }

// ================= UPLOAD =================

var weightRe = regexp.MustCompile(`^\d+(\.\d+)?$`)

type shipmentRow struct {
	vendor, shipmentID, weight string
	delivered                  time.Time
}

// parseRow validates one CSV record. If invalid, the second value is the reason.
func parseRow(rec []string) (shipmentRow, string) {
	if len(rec) != 4 {
		return shipmentRow{}, "wrong number of columns"
	}
	vendor := strings.TrimSpace(rec[0])
	shipID := strings.TrimSpace(rec[1])
	dateStr := strings.TrimSpace(rec[2])
	weight := strings.TrimSpace(rec[3])

	if vendor == "" {
		return shipmentRow{}, "missing vendor_code"
	}
	if shipID == "" {
		return shipmentRow{}, "missing shipment_id"
	}
	d, err := time.Parse("2006-01-02", dateStr)
	if err != nil {
		return shipmentRow{}, "invalid delivered_at"
	}
	if !weightRe.MatchString(weight) {
		return shipmentRow{}, "invalid weight_kg"
	}
	if f, _ := strconv.ParseFloat(weight, 64); f <= 0 || f > 9999999 {
		return shipmentRow{}, "weight_kg must be greater than 0"
	}
	return shipmentRow{vendor, shipID, weight, d}, ""
}

func (s *Service) UploadShipments(ctx context.Context, r io.Reader) (*domain.UploadResult, error) {
	reader := csv.NewReader(r)
	reader.FieldsPerRecord = -1 // we check column count ourselves, per row

	header, err := reader.Read()
	if err != nil {
		return nil, fmt.Errorf("%w: cannot read CSV header", domain.ErrBadInput)
	}
	want := []string{"vendor_code", "shipment_id", "delivered_at", "weight_kg"}
	if len(header) != len(want) {
		return nil, fmt.Errorf("%w: header must be %s", domain.ErrBadInput, strings.Join(want, ","))
	}
	for i := range want {
		h := strings.TrimSpace(strings.TrimPrefix(header[i], "\ufeff")) // strip Excel BOM
		if h != want[i] {
			return nil, fmt.Errorf("%w: header must be %s", domain.ErrBadInput, strings.Join(want, ","))
		}
	}

	result := &domain.UploadResult{Errors: []domain.RowError{}}

	err = s.repo.WithTx(ctx, func(tx *repository.Repository) error {
		for {
			rec, err := reader.Read()
			if errors.Is(err, io.EOF) {
				return nil
			}
			if err != nil {
				var pe *csv.ParseError
				if errors.As(err, &pe) { // malformed line: record and move on
					result.TotalRows++
					result.Errors = append(result.Errors, domain.RowError{Row: pe.Line, Reason: "malformed row"})
					continue
				}
				return err
			}
			line, _ := reader.FieldPos(0) // real line number in the file (header = line 1)
			result.TotalRows++

			row, reason := parseRow(rec)
			if reason != "" {
				result.Errors = append(result.Errors, domain.RowError{Row: line, Reason: reason})
				continue
			}
			inserted, err := tx.InsertShipment(ctx, row.vendor, row.shipmentID, row.delivered, row.weight)
			if err != nil {
				return err
			}
			if inserted {
				result.Inserted++
			} else {
				result.Duplicates++
			}
		}
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// ================= CALCULATE =================

func (s *Service) CalculatePayouts(ctx context.Context, week string) ([]domain.Payout, error) {
	start, end, err := WeekRange(week)
	if err != nil {
		return nil, err
	}
	err = s.repo.WithTx(ctx, func(tx *repository.Repository) error {
		aggs, err := tx.AggregateByVendor(ctx, start, end)
		if err != nil {
			return err
		}
		for _, a := range aggs {
			gross, tds, net := Calculate(a.Count, a.Heavy)
			if err := tx.UpsertDraftPayout(ctx, a.VendorCode, week, a.Count, gross, tds, net); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return s.repo.ListByWeek(ctx, week, 100000, 0)
}

// ================= LIST =================

func (s *Service) ListPayouts(ctx context.Context, week string, page, pageSize int) ([]domain.Payout, int, error) {
	if _, _, err := WeekRange(week); err != nil {
		return nil, 0, err
	}
	items, err := s.repo.ListByWeek(ctx, week, pageSize, (page-1)*pageSize)
	if err != nil {
		return nil, 0, err
	}
	total, err := s.repo.CountByWeek(ctx, week)
	return items, total, err
}

// ================= WORKFLOW =================

func (s *Service) Approve(ctx context.Context, id string) (*domain.Payout, error) {
	return s.transition(ctx, id, domain.Draft, domain.Approved, "")
}

func (s *Service) Send(ctx context.Context, id, idemKey string) (*domain.Payout, error) {
	return s.transition(ctx, id, domain.Approved, domain.Sent, idemKey)
}

func (s *Service) transition(ctx context.Context, id string, from, to domain.Status, key string) (*domain.Payout, error) {
	if _, err := uuid.Parse(id); err != nil {
		return nil, fmt.Errorf("%w: id is not a valid UUID", domain.ErrBadInput)
	}
	if !domain.CanTransition(from, to) {
		return nil, domain.ErrInvalidTransition
	}

	var out *domain.Payout
	err := s.repo.WithTx(ctx, func(tx *repository.Repository) error {
		// Retry with the same Idempotency-Key: return the saved response, change nothing.
		if key != "" {
			body, found, err := tx.GetIdempotent(ctx, key)
			if err != nil {
				return err
			}
			if found {
				var p domain.Payout
				if err := json.Unmarshal(body, &p); err != nil {
					return err
				}
				out = &p
				return nil
			}
		}

		ok, err := tx.Transition(ctx, id, from, to)
		if err != nil {
			return err
		}
		if !ok {
			// Nothing updated: either the payout doesn't exist (404) or is in the wrong state (409).
			if _, err := tx.GetByPublicID(ctx, id); err != nil {
				return err // ErrNotFound
			}
			return domain.ErrInvalidTransition
		}

		p, err := tx.GetByPublicID(ctx, id)
		if err != nil {
			return err
		}
		out = p
		if key != "" {
			body, _ := json.Marshal(p)
			return tx.SaveIdempotent(ctx, key, id, body)
		}
		return nil
	})
	return out, err
}
