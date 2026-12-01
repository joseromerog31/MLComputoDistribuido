CREATE TABLE IF NOT EXISTS ml_jobs (
 id TEXT PRIMARY KEY,
 status TEXT NOT NULL CHECK (status IN ('queued','processing','completed','failed')),
 requested_limit INT NOT NULL CHECK (requested_limit BETWEEN 1 AND 5000),
 total_records INT NOT NULL DEFAULT 0,
 tasks_total INT NOT NULL DEFAULT 0,
 tasks_completed INT NOT NULL DEFAULT 0,
 workers_used INT NOT NULL DEFAULT 0,
 distribution JSONB NOT NULL DEFAULT '[]'::jsonb,
 predictions JSONB NOT NULL DEFAULT '[]'::jsonb,
 error TEXT NOT NULL DEFAULT '',
 attempts INT NOT NULL DEFAULT 0,
 lease_until TIMESTAMPTZ,
 created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
 updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
