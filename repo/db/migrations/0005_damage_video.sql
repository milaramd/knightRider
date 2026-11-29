-- L5 review: the receptionist's single-take video of all the damage (rodi.intake.v1
-- damage_video: {media_url, name}) is stored on the inspection, so the review and the
-- intake sheet built from the DB rows keep it across devices.
-- Idempotent like 0001: Migrate() replays every file on each start.
ALTER TABLE inspections ADD COLUMN IF NOT EXISTS damage_video jsonb;
