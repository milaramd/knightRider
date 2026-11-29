-- The raw walk-around analysis is stored as report kind ANALYSIS; INTAKE is
-- reserved for the reviewed/finalized intake sheet.
-- Idempotent like 0001: Migrate() replays every file on each start.
ALTER TABLE reports DROP CONSTRAINT IF EXISTS reports_kind_check;
ALTER TABLE reports ADD CONSTRAINT reports_kind_check
    CHECK (kind IN ('CUSTOMER','INTAKE','COMPARE','ANALYSIS'));
