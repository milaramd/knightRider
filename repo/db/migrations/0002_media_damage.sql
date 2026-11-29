-- Hand-added L5 damages carry a required photo/video (media kind DAMAGE).
-- Idempotent like 0001: Migrate() replays every file on each start.
ALTER TABLE media DROP CONSTRAINT IF EXISTS media_kind_check;
ALTER TABLE media ADD CONSTRAINT media_kind_check
    CHECK (kind IN ('SIDEWALL','TREAD','WALKAROUND','FRAME','CROP','DEBUG','PLATE','DAMAGE'));
