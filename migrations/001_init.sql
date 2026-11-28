CREATE TABLE IF NOT EXISTS shipments (
  id           BIGSERIAL PRIMARY KEY,
  shipment_id  TEXT NOT NULL UNIQUE,
  vendor_code  TEXT NOT NULL,
  delivered_at DATE NOT NULL,
  weight_kg    NUMERIC(10,3) NOT NULL CHECK (weight_kg > 0)
);
CREATE INDEX IF NOT EXISTS idx_shipments_vendor_date ON shipments (vendor_code, delivered_at);

CREATE TABLE IF NOT EXISTS payouts (
  id             BIGSERIAL PRIMARY KEY,
  public_id      UUID NOT NULL DEFAULT gen_random_uuid() UNIQUE,
  vendor_code    TEXT NOT NULL,
  week           TEXT NOT NULL,
  shipment_count INT  NOT NULL,
  gross          BIGINT NOT NULL,
  tds            BIGINT NOT NULL,
  net            BIGINT NOT NULL,
  status         TEXT NOT NULL DEFAULT 'DRAFT',
  created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
  UNIQUE (vendor_code, week)
);

CREATE TABLE IF NOT EXISTS idempotency_keys (
  key        TEXT PRIMARY KEY,
  public_id  UUID NOT NULL,
  response   JSONB NOT NULL,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);