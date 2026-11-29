-- L5 review sync.
-- Idempotent like 0001: Migrate() replays every file on each start.

-- Idempotency key of a damage the receptionist added by hand. The device
-- generates it when the damage is added and sends it with the POST, so a
-- retried POST (response lost, review left before it answered) returns the
-- stored row instead of inserting the damage twice.
ALTER TABLE damages ADD COLUMN IF NOT EXISTS client_id text;
CREATE UNIQUE INDEX IF NOT EXISTS damages_inspection_client_id
    ON damages (inspection_id, client_id) WHERE client_id IS NOT NULL;

-- Last change of the stored review (a damage added, edited or replaced by a
-- re-analysis, the damage video set). A frozen INTAKE older than this is stale:
-- the check-out comparison then reads the review rows instead.
ALTER TABLE inspections ADD COLUMN IF NOT EXISTS review_at timestamptz;
