-- 0002_dismissed.sql — soft-dismiss for unfinished inspections (Home list).
-- Applied with the others at start-up; idempotent. Rows are never deleted:
-- a dismissed inspection keeps its media and results, it is just hidden from
-- GET /api/v1/inspections?unfinished=1.
ALTER TABLE inspections ADD COLUMN IF NOT EXISTS dismissed_at timestamptz;
CREATE INDEX IF NOT EXISTS inspections_unfinished_idx
    ON inspections(started_at DESC) WHERE status <> 'DONE' AND dismissed_at IS NULL;
