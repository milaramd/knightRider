-- L5 pipeline: keep each AI damage's evidence (frame, crop, bbox, media_url) and
-- the zone label the analyser produced, so GET /inspections/{id} returns the
-- same rodi.intake.v1 damage the review screen edits.
-- Idempotent like 0001: Migrate() replays every file on each start.
ALTER TABLE damages ADD COLUMN IF NOT EXISTS evidence jsonb;
ALTER TABLE damages ADD COLUMN IF NOT EXISTS zone_label_es text NOT NULL DEFAULT '';
