-- The reconciliation job: each run of its checks, and the disagreements
-- they found. A disagreement found again stays one open finding; one a
-- later run no longer finds is resolved.
CREATE SCHEMA reconciliation;

CREATE TABLE reconciliation.runs (
    id          uuid PRIMARY KEY,
    trigger     text NOT NULL CHECK (trigger IN ('scheduled', 'manual')),
    -- The admin who started a manual run.
    started_by  uuid,
    status      text NOT NULL CHECK (status IN ('running', 'clean', 'findings', 'failed')),
    started_at  timestamptz NOT NULL,
    finished_at timestamptz,
    found       integer NOT NULL DEFAULT 0 CHECK (found >= 0),
    opened      integer NOT NULL DEFAULT 0 CHECK (opened >= 0),
    cleared     integer NOT NULL DEFAULT 0 CHECK (cleared >= 0),
    error       text NOT NULL DEFAULT '' CHECK (length(error) <= 500),

    CONSTRAINT runs_finished CHECK ((status = 'running') = (finished_at IS NULL)),
    CONSTRAINT runs_started_by CHECK ((trigger = 'manual') = (started_by IS NOT NULL))
);

-- One run at a time, across every API instance.
CREATE UNIQUE INDEX runs_one_running ON reconciliation.runs ((true)) WHERE status = 'running';
CREATE INDEX runs_started_idx ON reconciliation.runs (started_at DESC, id DESC);

CREATE TABLE reconciliation.findings (
    id              uuid PRIMARY KEY,
    check_name      text NOT NULL CHECK (check_name ~ '^[a-z][a-z0-9_]{0,39}$'),
    kind            text NOT NULL CHECK (kind ~ '^[a-z][a-z0-9_]{0,59}$'),
    entity_type     text NOT NULL CHECK (entity_type ~ '^[a-z][a-z0-9_]{0,49}$'),
    entity_id       uuid NOT NULL,
    -- Kobo: what the records say it should be, and what was found.
    expected        bigint NOT NULL,
    actual          bigint NOT NULL,
    detail          text NOT NULL DEFAULT '' CHECK (length(detail) <= 500),
    first_run_id    uuid NOT NULL REFERENCES reconciliation.runs (id),
    last_run_id     uuid NOT NULL REFERENCES reconciliation.runs (id),
    first_seen_at   timestamptz NOT NULL,
    last_seen_at    timestamptz NOT NULL,
    resolved_at     timestamptz,
    resolved_run_id uuid REFERENCES reconciliation.runs (id),

    CONSTRAINT findings_resolved CHECK ((resolved_at IS NULL) = (resolved_run_id IS NULL))
);

-- One open finding per disagreement.
CREATE UNIQUE INDEX findings_one_open ON reconciliation.findings (kind, entity_id) WHERE resolved_at IS NULL;
CREATE INDEX findings_open_idx ON reconciliation.findings (first_seen_at, id) WHERE resolved_at IS NULL;
