-- 0001_init.sql — Rodi Vision schema (Postgres 17).
-- Applied by rodi-api at start-up (embedded, idempotent) or `make migrate`.
-- Queries: hand-written pgx in internal/store for the scaffold; move to sqlc
-- (db/queries/*.sql -> internal/store/db) once the shape settles.
-- Queue: own `jobs` table with FOR UPDATE SKIP LOCKED (internal/jobs);
-- River is the documented upgrade path, not used for the weekend.
-- Enums are TEXT + CHECK (cheaper to change mid-hackathon than CREATE TYPE).

CREATE TABLE IF NOT EXISTS vehicles (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    plate       text NOT NULL UNIQUE,              -- normalised: upper-case, single spaces
    make_model  text,
    color       text,
    created_at  timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS inspections (
    id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    vehicle_id    uuid NOT NULL REFERENCES vehicles(id),
    kind          text NOT NULL DEFAULT 'CHECKIN' CHECK (kind IN ('CHECKIN','CHECKOUT')),
    checkin_id    uuid REFERENCES inspections(id),  -- set on CHECKOUT
    status        text NOT NULL DEFAULT 'CAPTURING'
                  CHECK (status IN ('CAPTURING','PROCESSING','REVIEW','DONE')),
    order_no      text,
    odometer_km   integer,
    centre        text,
    created_by    text,
    public_token  text NOT NULL UNIQUE,             -- 128-bit random, base32; customer link /r/{token}
    started_at    timestamptz NOT NULL DEFAULT now(),
    finished_at   timestamptz
);
CREATE INDEX IF NOT EXISTS inspections_vehicle_idx ON inspections(vehicle_id, started_at DESC);

CREATE TABLE IF NOT EXISTS media (
    id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    inspection_id    uuid NOT NULL REFERENCES inspections(id) ON DELETE CASCADE,
    kind             text NOT NULL CHECK (kind IN ('SIDEWALL','TREAD','WALKAROUND','FRAME','CROP','DEBUG','PLATE')),
    wheel_pos        text CHECK (wheel_pos IN ('FL','FR','RL','RR')),
    zone_hint        text CHECK (zone_hint IN ('INNER','CENTER','OUTER')),
    sha256           char(64) NOT NULL,
    ext              text NOT NULL,                 -- blob path = data/media/sha[0:2]/sha.ext
    mime             text,
    bytes            bigint,
    width            integer,
    height           integer,
    duration_ms      integer,
    t_ms             integer,                       -- FRAME/CROP: timestamp in parent video
    parent_media_id  uuid REFERENCES media(id),
    original_name    text,
    quality          jsonb NOT NULL DEFAULT '{}',   -- client gates: {blur, exposure, forced}
    created_at       timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS media_inspection_idx ON media(inspection_id, kind);

-- L1/L2: one row per wheel; full rodi.tyre.v1 kept in `result`.
CREATE TABLE IF NOT EXISTS tyres (
    inspection_id  uuid NOT NULL REFERENCES inspections(id) ON DELETE CASCADE,
    wheel_pos      text NOT NULL CHECK (wheel_pos IN ('FL','FR','RL','RR')),
    raw_text       text,
    width_mm       integer,
    aspect_pct     integer,
    rim_in         numeric(4,1),
    load_index     integer,
    speed_symbol   text,
    dot_week       integer,
    dot_year       integer,
    confidence     real,
    source         text NOT NULL CHECK (source IN ('AUTO','CORRECTED','MANUAL')),
    result         jsonb NOT NULL,
    media_ids      uuid[] NOT NULL DEFAULT '{}',
    updated_at     timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (inspection_id, wheel_pos)
);

-- L3: one row per wheel; full rodi.tread.v1 kept in `result`.
CREATE TABLE IF NOT EXISTS tread_readings (
    inspection_id  uuid NOT NULL REFERENCES inspections(id) ON DELETE CASCADE,
    wheel_pos      text NOT NULL CHECK (wheel_pos IN ('FL','FR','RL','RR')),
    inner_mm       numeric(3,1),
    center_mm      numeric(3,1),
    outer_mm       numeric(3,1),
    min_mm         numeric(3,1),
    status         text CHECK (status IN ('ILLEGAL','CHANGE','PLAN','OK')),
    method         text,
    confidence     real,
    source         text NOT NULL CHECK (source IN ('AUTO','CORRECTED','MANUAL','GAUGE')),
    result         jsonb NOT NULL,
    media_ids      uuid[] NOT NULL DEFAULT '{}',
    updated_at     timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (inspection_id, wheel_pos)
);

-- L5: damage list. Only a human moves status to CONFIRMED.
CREATE TABLE IF NOT EXISTS damages (
    id                 uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    inspection_id      uuid NOT NULL REFERENCES inspections(id) ON DELETE CASCADE,
    seq                integer NOT NULL,            -- Nº on the sheet
    part               text NOT NULL,               -- schemas/zones.json part
    side               text NOT NULL CHECK (side IN ('LEFT','RIGHT','CENTER','BOTH')),
    position           text,
    type               text NOT NULL CHECK (type IN ('SCRATCH','SCUFF','DENT','CHIP','CRACK','MISSING','FADED','OTHER')),
    description_es     text NOT NULL DEFAULT '',
    severity           text CHECK (severity IN ('LOW','MEDIUM','HIGH')),
    confidence         real NOT NULL DEFAULT 0,
    status             text NOT NULL DEFAULT 'PENDING' CHECK (status IN ('PENDING','CONFIRMED','REJECTED')),
    source             text NOT NULL CHECK (source IN ('AI','MANUAL')),
    t_start_ms         integer,
    t_end_ms           integer,
    overview_media_id  uuid REFERENCES media(id),
    crop_media_id      uuid REFERENCES media(id),
    bbox               jsonb,                       -- [x,y,w,h] normalised in overview frame
    diag_x             real,
    diag_y             real,
    group_id           text,                        -- same incident
    checkin_damage_id  uuid REFERENCES damages(id), -- CHECKOUT: matched entry damage
    updated_by         text,
    updated_at         timestamptz NOT NULL DEFAULT now(),
    UNIQUE (inspection_id, seq)
);

CREATE TABLE IF NOT EXISTS reports (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    inspection_id  uuid NOT NULL REFERENCES inspections(id) ON DELETE CASCADE,
    kind           text NOT NULL CHECK (kind IN ('CUSTOMER','INTAKE','COMPARE')),
    version        integer NOT NULL DEFAULT 1,
    data           jsonb NOT NULL,                  -- rodi.report.v1 | rodi.intake.v1 | rodi.compare.v1
    html_sha256    char(64),
    pdf_sha256     char(64),
    created_at     timestamptz NOT NULL DEFAULT now(),
    UNIQUE (inspection_id, kind, version)
);

-- Queue (internal/jobs).
CREATE TABLE IF NOT EXISTS jobs (
    id             bigserial PRIMARY KEY,
    kind           text NOT NULL,
    inspection_id  uuid REFERENCES inspections(id) ON DELETE CASCADE,
    payload        jsonb NOT NULL DEFAULT '{}',
    state          text NOT NULL DEFAULT 'queued' CHECK (state IN ('queued','running','done','failed')),
    priority       smallint NOT NULL DEFAULT 0,
    attempt        integer NOT NULL DEFAULT 0,
    max_attempts   integer NOT NULL DEFAULT 3,
    run_after      timestamptz NOT NULL DEFAULT now(),
    locked_by      text,
    last_error     text,
    result         jsonb,
    created_at     timestamptz NOT NULL DEFAULT now(),
    started_at     timestamptz,
    finished_at    timestamptz
);
CREATE INDEX IF NOT EXISTS jobs_ready_idx ON jobs(priority DESC, id) WHERE state = 'queued';

-- Audit trail + SSE replay (Last-Event-ID = id).
CREATE TABLE IF NOT EXISTS events (
    id             bigserial PRIMARY KEY,
    inspection_id  uuid NOT NULL REFERENCES inspections(id) ON DELETE CASCADE,
    type           text NOT NULL,
    actor          text,                            -- 'system' | receptionist id
    data           jsonb NOT NULL DEFAULT '{}',
    at             timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS events_inspection_idx ON events(inspection_id, id);
