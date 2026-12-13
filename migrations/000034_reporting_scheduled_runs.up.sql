-- Tracks each scheduled notice pass (a monthly summary, a day's reminders)
-- so a pass resumes where it stopped and runs once per period.

CREATE TABLE reporting.scheduled_runs (
    job          text NOT NULL CHECK (job IN ('monthly_summary', 'split_reminder')),
    -- The month summarised (YYYY-MM) or the salary date reminded (YYYY-MM-DD).
    period       text NOT NULL CHECK (length(period) BETWEEN 7 AND 10),
    -- The last user handled; the next batch starts after it.
    cursor       uuid,
    sent         integer NOT NULL DEFAULT 0 CHECK (sent >= 0),
    completed_at timestamptz,
    updated_at   timestamptz NOT NULL,
    PRIMARY KEY (job, period)
);
