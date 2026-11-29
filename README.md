# Vendor Payout API

A small service that ingests shipment CSVs, calculates weekly vendor payouts from a slab-based rate card, and moves each payout through DRAFT → APPROVED → SENT.

**Stack:** Go + Echo, PostgreSQL (pgx), React + TypeScript + Tailwind, Docker Compose.

## Setup and run

Requirements: Docker Desktop (with Compose). Nothing else is needed.

```bash
git clone https://github.com/ekanshrathi/vendor-payout.git
cd vendor-payout
docker compose up --build
```

- UI: http://localhost:3000
- API: http://localhost:8080 (if 8080 is busy on your machine, run `APP_PORT=8081 docker compose up --build` and use 8081 in the curl examples below)
- Tables are created automatically at startup (embedded SQL migration, safe to re-run).

Run tests (requires Go): `go test ./...`

Reset all data: `docker compose down -v`

## API examples

A sample file is included as `sample.csv` (row 5 has an invalid date on purpose).

```bash
# Upload shipments
curl -F "file=@sample.csv" localhost:8080/shipments/upload
# {"total_rows":4,"inserted":3,"duplicates":0,"errors":[{"row":5,"reason":"invalid delivered_at"}]}

# Calculate payouts for an ISO week (Mon-Sun)
curl -X POST "localhost:8080/payouts/calculate?week=2026-W47"

# List payouts (paginated; page_size max 100)
curl "localhost:8080/payouts?week=2026-W47&page=1&page_size=20"

# Approve (DRAFT -> APPROVED). Replace <ID> with an "id" from the list.
curl -X POST localhost:8080/payouts/<ID>/approve

# Send (APPROVED -> SENT)
curl -X POST localhost:8080/payouts/<ID>/send

# Send with an Idempotency-Key (a retry returns the saved response, never pays twice)
curl -X POST -H "Idempotency-Key: abc-123" localhost:8080/payouts/<ID>/send
```

Error responses:

| Status | When |
|---|---|
| 400 | Bad week format, bad CSV header, missing file, malformed id |
| 404 | Payout id does not exist |
| 409 | Invalid transition (e.g. send a DRAFT, send twice) |
| 500 | Unexpected error (details only in server logs) |

Amounts in responses are in rupees with 2 decimals.

## Design decisions

- **Layers:** handler → service → repository. Handlers only parse HTTP and map errors to status codes (one `respondError` function). Services hold the rules. Only the repository runs SQL.
- **Money is integer paise internally.** No floats. TDS is `(gross*2 + 50) / 100`, which is 2% rounded half-up using integer math. The worked example (520 shipments, 10 heavy) gives 6220.00 / 124.40 / 6095.60.
- **Atomic transitions.** Approve and send are a single `UPDATE ... WHERE status = <expected>`. Two simultaneous requests cannot both succeed, so there is no read-then-write race. If zero rows change, a lookup decides 404 vs 409.
- **Transactions.** Upload, calculation and transitions each run in one transaction (`WithTx`: commit on success, roll back on error).
- **Duplicates.** `shipment_id` is `UNIQUE` and inserts use `ON CONFLICT DO NOTHING`, so duplicates (including inside one file) are counted as duplicates and never double-counted, even under concurrent uploads.
- **Row numbers** come from the CSV reader's real line position, so the header is line 1 and the first data row is row 2.
- **Public IDs.** Responses expose a UUID (`public_id`); the integer primary key stays internal.
- **Idempotency.** `Idempotency-Key` on `/send` stores the response in the same transaction as the status change. A retry returns the stored response.
- **Pagination** on `GET /payouts` (`page`, `page_size`, with `total` in the response).
- **Tests:** unit tests for the slab calculation (0, 1, 499, 500, 501, the worked example), TDS rounding, status transitions, and ISO week parsing.

## Assumptions

- A shipment belongs to the week of its `delivered_at` date (ISO week, Monday to Sunday).
- Recalculating a week updates only DRAFT payouts. APPROVED and SENT payouts are never changed, even if new shipments were uploaded later.
- Vendors are created implicitly from `vendor_code`; there is no vendor table because the spec does not define one.
- The spec has no section 3.4; I treated it as a numbering slip.
- `week` is required on the list endpoint.
- The `Idempotency-Key` is global (not scoped per payout).
- Weight accepts plain decimals (e.g. `2.5`); anything else is rejected as `invalid weight_kg`.
- Surcharge applies to weight strictly greater than 5 kg.

## If data grew to 10 lakh (1 million) shipments per week

Row-by-row inserts inside one transaction would be too slow, so I would stream the CSV and bulk-load it in batches with PostgreSQL `COPY` (or multi-row inserts into a staging table, then `INSERT ... ON CONFLICT`). Upload would become asynchronous: store the file, return a job id, process it in a background worker, and let the client poll for the result. I would partition `shipments` by `delivered_at` (weekly) so the weekly aggregation reads one partition, and keep the aggregation in SQL (already done) or maintain running per-vendor counters. For listing, I would use keyset pagination instead of `OFFSET` and add read replicas or caching.