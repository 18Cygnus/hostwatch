-- ============================================================================
-- metrics.db  |  hostwatch v0.1  |  migration 0001_init  (baseline)
--
-- Holds time series and volatile operational state: raw host samples,
-- rollups, uptime-check results, host presence, the notification outbox and the
-- hub event stream. This file is NOT backed up and is safe to lose: the hub
-- recreates it empty and refills it from agents and probes. Nothing here is a
-- source of truth for configuration.
--
-- There are NO foreign keys, and none to hostwatch.db: host_id and check_id are
-- plain values. Orphans (deleted hosts/checks) are removed by the orphan sweep
-- job (02-data-model.md section 7.4). Readers MAY ATTACH this file read-only
-- to a hostwatch.db reader connection for joins; the writers never attach.
--
-- Conventions: same as schema-hostwatch.sql (STRICT, epoch seconds UTC, ids are
-- text ULIDs with prefix). Bucket timestamps (`ts` in rollups) are the START of
-- the bucket, aligned to UTC (60 s or 3600 s).
-- Retention: stated on each table; the jobs read hub_settings.retention_*.
-- The migration runner applies this file the same way as schema-hostwatch.sql
-- (PRAGMA prelude per connection, the rest in one transaction) and inserts the
-- schema_migrations row itself.
-- ============================================================================

-- ---- connection prelude (run on EVERY new connection) ----------------------
-- auto_vacuum only takes effect on a brand-new file, so it comes first.
-- application_id = 'HWMT' (0x48574D54).
PRAGMA auto_vacuum = INCREMENTAL;   -- retention jobs hand freed pages back with incremental_vacuum
PRAGMA application_id = 1213680980;
PRAGMA journal_mode = WAL;
PRAGMA synchronous = NORMAL;        -- WAL + NORMAL cannot corrupt; a power cut may drop the last ~second of samples
PRAGMA foreign_keys = OFF;          -- there are none; stated so nobody adds cross-file expectations
PRAGMA busy_timeout = 5000;
PRAGMA wal_autocheckpoint = 2000;
PRAGMA journal_size_limit = 134217728;  -- 128 MiB cap on the -wal file after a checkpoint
PRAGMA temp_store = MEMORY;
PRAGMA cache_size = -8192;         -- 8 MiB

-- ---- 0. migrations and meta ------------------------------------------------
CREATE TABLE schema_migrations (
  version     INTEGER PRIMARY KEY CHECK (version > 0),
  name        TEXT    NOT NULL,
  checksum    TEXT    NOT NULL CHECK (length(checksum) = 64),
  app_version TEXT    NOT NULL,
  applied_at  INTEGER NOT NULL DEFAULT (unixepoch()),
  duration_ms INTEGER NOT NULL DEFAULT 0
) STRICT;

-- Small key/value store for volatile operational state. Known keys:
--   rollup_1m.watermark        last closed minute bucket written to host_rollups_1m
--   rollup_1h.watermark        last closed hour bucket written to host_rollups_1h
--   check_rollup_1h.watermark  last closed hour bucket written to check_rollups_1h
--   startup.grace_until        epoch; presence alerts are held until then
--   heartbeat.last_ping_at / heartbeat.last_ok / heartbeat.last_error
--   job.<name>.last_run_at     last run of a retention or maintenance job
CREATE TABLE metrics_meta (
  key        TEXT PRIMARY KEY CHECK (length(key) BETWEEN 1 AND 100),
  value      TEXT NOT NULL,
  updated_at INTEGER NOT NULL DEFAULT (unixepoch())
) STRICT, WITHOUT ROWID;

-- ---- 1. host samples (raw) -------------------------------------------------
-- One row per accepted agent sample (default every 15 s). A duplicate (agent
-- retry) hits uq_host_samples_identity and is ignored (ON CONFLICT DO NOTHING,
-- which also covers the primary key; a CHECK violation still fails). The
-- identity is what the agent sent, never the corrected `ts`: `agent_ts` is `ts`
-- before the shift, and uptime_seconds tells apart two samples that have the
-- same agent_ts after the agent clock stepped back.
-- `ts` is the agent's collection time AFTER the hub's clock-skew correction
-- (04-agent-protocol.md section 6: a push is shifted when the skew is large or
-- the previous shift still applies, and rejected when it is huge). This file only stores the corrected value.
-- Retention: hub_settings.retention_samples_hours (default 48 h), deleted per
-- host by primary-key range.
CREATE TABLE host_samples (
  host_id             TEXT    NOT NULL,
  ts                  INTEGER NOT NULL,
  agent_ts            INTEGER NOT NULL,
  cpu_pct             REAL    CHECK (cpu_pct IS NULL OR cpu_pct BETWEEN 0 AND 100),
  load1               REAL,
  load5               REAL,
  load15              REAL,
  mem_total_bytes     INTEGER,
  mem_available_bytes INTEGER,   -- MemAvailable, not "free"
  swap_total_bytes    INTEGER,
  swap_used_bytes     INTEGER,
  net_rx_bps          INTEGER,   -- bytes per second since the previous sample, all non-loopback interfaces
  net_tx_bps          INTEGER,
  -- The fullest real mount (highest used %) of the sample. Charts and the
  -- 'disk' metric_threshold rule read these four columns. Per-mount detail is in
  -- host_disks_1m.
  disk_used_pct       REAL    CHECK (disk_used_pct IS NULL OR disk_used_pct BETWEEN 0 AND 100),
  disk_used_bytes     INTEGER,
  disk_total_bytes    INTEGER,
  disk_worst_mount    TEXT,
  uptime_seconds      INTEGER,
  mem_used_pct        REAL GENERATED ALWAYS AS
    (CASE WHEN mem_total_bytes > 0 AND mem_available_bytes IS NOT NULL
          THEN 100.0 * (mem_total_bytes - mem_available_bytes) / mem_total_bytes END) VIRTUAL,
  mem_avail_pct       REAL GENERATED ALWAYS AS
    (CASE WHEN mem_total_bytes > 0 AND mem_available_bytes IS NOT NULL
          THEN 100.0 * mem_available_bytes / mem_total_bytes END) VIRTUAL,
  PRIMARY KEY (host_id, ts)
) STRICT, WITHOUT ROWID;
CREATE UNIQUE INDEX uq_host_samples_identity ON host_samples(host_id, agent_ts, coalesce(uptime_seconds, -1));

-- Per-mount disk points, ONE row per mount per minute (the writer keeps the first
-- sample of each minute: INSERT OR IGNORE with ts = minute start). Feeds the
-- per-mount table in the host detail and the disk_forecast regression.
-- Retention: hub_settings.retention_disk_points_hours (default 72 h).
CREATE TABLE host_disks_1m (
  host_id     TEXT    NOT NULL,
  mount       TEXT    NOT NULL CHECK (length(mount) BETWEEN 1 AND 255),
  ts          INTEGER NOT NULL,        -- minute start
  used_bytes  INTEGER NOT NULL,
  total_bytes INTEGER NOT NULL CHECK (total_bytes > 0), free_bytes INTEGER, used_pct REAL GENERATED ALWAYS AS
  (coalesce(100.0 * used_bytes / nullif(used_bytes + coalesce(free_bytes, total_bytes - used_bytes), 0), 0)) VIRTUAL,
  PRIMARY KEY (host_id, mount, ts)
) STRICT, WITHOUT ROWID;

-- ---- 2. host rollups -------------------------------------------------------
-- host_rollups_1m is built from host_samples by the minute rollup job; it is an
-- idempotent upsert (INSERT ... SELECT ... ON CONFLICT DO UPDATE), so job
-- restarts are safe. A push that stores a sample in a bucket already rolled up
-- rebuilds that host's minute and hour buckets in its own transaction.
-- avg() returns REAL: STRICT tables reject it in INTEGER columns, so averages
-- of integer metrics are stored as REAL and maxima as INTEGER.
-- disk_*_bytes_max: highest value of the worst-mount bytes in the bucket.
-- `n` = number of samples in the bucket. For the 1m tier it doubles as the
-- heartbeat count per minute (expected: 60 / agent interval).
-- cpu_n, mem_n, load1_n, net_rx_n, net_tx_n = samples in the bucket that carry
-- the value (any of them may be NULL in a sample). Each is the weight of the
-- matching average; mem_n also covers mem_avail_pct.
-- Retention: hub_settings.retention_rollup_1m_days (default 14 d).
CREATE TABLE host_rollups_1m (
  host_id               TEXT    NOT NULL,
  ts                    INTEGER NOT NULL,   -- minute start
  n                     INTEGER NOT NULL CHECK (n > 0),
  cpu_n                 INTEGER NOT NULL DEFAULT 0,
  mem_n                 INTEGER NOT NULL DEFAULT 0,
  load1_n               INTEGER NOT NULL DEFAULT 0,
  net_rx_n              INTEGER NOT NULL DEFAULT 0,
  net_tx_n              INTEGER NOT NULL DEFAULT 0,
  cpu_avg               REAL,
  cpu_max               REAL,
  mem_used_avg          REAL,
  mem_used_max          REAL,
  mem_avail_pct_min     REAL,
  load1_avg             REAL,
  load1_max             REAL,
  net_rx_avg            REAL,
  net_rx_max            INTEGER,
  net_tx_avg            REAL,
  net_tx_max            INTEGER,
  disk_used_pct_max     REAL,
  disk_used_bytes_max   INTEGER,
  disk_total_bytes_max  INTEGER,
  uptime_min_seconds    INTEGER,            -- lowest uptime in the bucket; a drop vs the previous bucket = reboot
  PRIMARY KEY (host_id, ts)
) STRICT, WITHOUT ROWID;

-- Same columns, built from host_rollups_1m (each average weighted by its count).
-- Retention: hub_settings.retention_rollup_1h_days (default 90 d).
CREATE TABLE host_rollups_1h (
  host_id               TEXT    NOT NULL,
  ts                    INTEGER NOT NULL,   -- hour start
  n                     INTEGER NOT NULL CHECK (n > 0),
  cpu_n                 INTEGER NOT NULL DEFAULT 0,
  mem_n                 INTEGER NOT NULL DEFAULT 0,
  load1_n               INTEGER NOT NULL DEFAULT 0,
  net_rx_n              INTEGER NOT NULL DEFAULT 0,
  net_tx_n              INTEGER NOT NULL DEFAULT 0,
  cpu_avg               REAL,
  cpu_max               REAL,
  mem_used_avg          REAL,
  mem_used_max          REAL,
  mem_avail_pct_min     REAL,
  load1_avg             REAL,
  load1_max             REAL,
  net_rx_avg            REAL,
  net_rx_max            INTEGER,
  net_tx_avg            REAL,
  net_tx_max            INTEGER,
  disk_used_pct_max     REAL,
  disk_used_bytes_max   INTEGER,
  disk_total_bytes_max  INTEGER,
  uptime_min_seconds    INTEGER,
  PRIMARY KEY (host_id, ts)
) STRICT, WITHOUT ROWID;

-- ---- 3. host presence ------------------------------------------------------
-- One row per host. Created at enrollment with first_seen_at = NULL (the UI
-- shows "waiting for first heartbeat" while it is NULL); last_seen_at is updated
-- on every push that passes authentication and the rate limit and never goes back,
-- unless the stored value is more than 60 s ahead of the hub clock; the other
-- columns only on a valid push. At start the hub inserts a row (last_seen_at = now) for every
-- host that has none, for example after metrics.db was lost. The alert engine
-- reads last_seen_at for host_offline and uses
-- max(last_seen_at, startup/restore grace end) as the effective value; it never
-- rewrites last_seen_at for grace.
-- Retention: none (one row per host); the orphan sweep deletes rows of deleted
-- hosts.
CREATE TABLE host_presence (
  host_id                   TEXT    PRIMARY KEY,
  first_seen_at             INTEGER,           -- first valid push
  last_seen_at              INTEGER NOT NULL,  -- last push that passed authentication and the rate limit, even if its body was rejected (or the row's creation time)
  last_sample_ts            INTEGER,           -- ts of the newest stored sample
  reported_interval_seconds INTEGER,           -- interval the agent says it uses
  last_remote_ip            TEXT,              -- IP of the last valid push as seen by the hub (after trusted-proxy handling)
  last_agent_version        TEXT,
  last_uptime_seconds       INTEGER,           -- from the last sample, for the host_rebooted rule
  clock_skew_ms             INTEGER,           -- agent sent_at minus hub receive time at the last valid push or one rejected with invalid_timestamp, ms (positive = agent clock ahead; 04-agent-protocol.md section 6); NULL = unknown
  clock_shift_ms            INTEGER            -- clock_skew_ms behind the last shift applied to sample ts, ms (every ts is moved by minus this value); NULL = no shift (never set, or cleared by a later push that stored a sample)
) STRICT, WITHOUT ROWID;

-- ---- 4. uptime check results ------------------------------------------------
-- One row per probe cycle (retries inside a cycle are not separate rows). v0.1
-- has a single probe location, 'hub'; the column exists so more locations can be
-- added without a migration. "Run now" in the same second replaces the row
-- (INSERT OR REPLACE). A cycle that could not run at all (for example ICMP not
-- permitted on this machine) writes NO row: check_state.last_error carries it.
-- Retention: hub_settings.retention_check_results_days (default 7 d).
CREATE TABLE check_results (
  check_id        TEXT    NOT NULL,
  probe           TEXT    NOT NULL DEFAULT 'hub',
  ts              INTEGER NOT NULL,
  ok              INTEGER NOT NULL CHECK (ok IN (0, 1)),
  slow            INTEGER NOT NULL DEFAULT 0 CHECK (slow IN (0, 1)),
  latency_ms      INTEGER,              -- NULL on timeout or refusal
  status_code     INTEGER,              -- http only
  error           TEXT CHECK (error IS NULL OR error IN
                  ('timeout', 'dns', 'refused', 'unreachable', 'tls', 'cert_expired', 'status', 'keyword', 'blocked', 'internal')),
  tls_days_left   INTEGER,              -- https only, from the leaf certificate
  in_maintenance  INTEGER NOT NULL DEFAULT 0 CHECK (in_maintenance IN (0, 1)), -- excluded from uptime %
  trigger         TEXT NOT NULL DEFAULT 'scheduled' CHECK (trigger IN ('scheduled', 'manual')),
  PRIMARY KEY (check_id, probe, ts)
) STRICT, WITHOUT ROWID;

-- Hourly rollup of check_results. Uptime % = ok_runs / (runs - maint_runs).
-- latency_p95_ms is computed in Go (SQLite has no percentile function) and is
-- written by the same upsert.
-- The 90-day bar is computed per local day (hub timezone) from these rows:
--   day = 'down'    if fail_runs >= 0.05 * (runs - maint_runs)
--   day = 'partial' if 0 < fail_runs < 0.05 * (runs - maint_runs)
--   day = 'ok'      if fail_runs = 0 and the day has runs
--   no row for the day = no data (never drawn as ok)
-- Retention: hub_settings.retention_check_rollups_days (default 120 d).
CREATE TABLE check_rollups_1h (
  check_id          TEXT    NOT NULL,
  probe             TEXT    NOT NULL DEFAULT 'hub',
  ts                INTEGER NOT NULL,   -- hour start
  runs              INTEGER NOT NULL CHECK (runs > 0),
  ok_runs           INTEGER NOT NULL,
  fail_runs         INTEGER NOT NULL,
  slow_runs         INTEGER NOT NULL,
  maint_runs        INTEGER NOT NULL DEFAULT 0,  -- runs inside a maintenance window
  latency_avg_ms    REAL,
  latency_min_ms    INTEGER,
  latency_max_ms    INTEGER,
  latency_p95_ms    INTEGER,
  tls_days_left_min INTEGER,
  PRIMARY KEY (check_id, probe, ts)
) STRICT, WITHOUT ROWID;

-- Current state of each check: restart continuity for the consecutive counters
-- and a cheap source for the Uptime list (state, last checked).
--   state 'crit' = the last cycle failed;
--   state 'warn' = the last 3 cycles passed but all were slower than slow_ms;
--   state 'ok'   = otherwise after the first result; 'unknown' before it.
-- Paused is read from checks.paused_at, not stored here.
-- Retention: none; the orphan sweep deletes rows of deleted checks.
CREATE TABLE check_state (
  check_id              TEXT    PRIMARY KEY,
  state                 TEXT    NOT NULL DEFAULT 'unknown' CHECK (state IN ('unknown', 'ok', 'warn', 'crit')),
  state_since           INTEGER NOT NULL,
  consecutive_failures  INTEGER NOT NULL DEFAULT 0,
  consecutive_successes INTEGER NOT NULL DEFAULT 0,
  last_result_at        INTEGER,
  last_ok_at            INTEGER,
  last_fail_at          INTEGER,
  last_latency_ms       INTEGER,
  last_error            TEXT,       -- error code of the last failed cycle, or 'icmp_not_permitted'
  tls_days_left         INTEGER
) STRICT, WITHOUT ROWID;

-- ---- 5. event stream --------------------------------------------------------
-- Feeds the Overview "Event stream" and the Events list of the host detail.
-- Alert events are also in hostwatch.db (incident_events); they are repeated
-- here as one line each so a single indexed query returns a time-ordered stream.
-- Retention: hub_settings.retention_events_days (default 7 d).
CREATE TABLE "hub_events" (
  id          INTEGER PRIMARY KEY,
  ts          INTEGER NOT NULL DEFAULT (unixepoch()),
  kind        TEXT    NOT NULL CHECK (kind IN
              ('host_enrolled', 'host_online', 'host_offline', 'check_state', 'incident_opened', 'incident_resolved',
               'hub_offline', 'hub_online')),
  level       TEXT    NOT NULL DEFAULT 'info' CHECK (level IN ('info', 'warn', 'crit', 'ok')),
  host_id     TEXT,
  check_id    TEXT,
  incident_id TEXT,
  text        TEXT    NOT NULL CHECK (length(text) <= 300)
) STRICT;
CREATE INDEX idx_hub_events_ts   ON hub_events(ts DESC);
CREATE INDEX idx_hub_events_host ON hub_events(host_id, ts DESC) WHERE host_id IS NOT NULL;

-- ---- 6. notification outbox -------------------------------------------------
-- Queue between the alert engine and the notifier: retry with backoff
-- (10 s, 30 s, 2 min, 10 min, 30 min, then give up), and notifications held
-- until the daily digest. Lives here (not in hostwatch.db) on purpose: a
-- restore must never replay stale notifications.
-- Retention: rows in state sent/failed/dropped are deleted after 7 days.
CREATE TABLE notification_outbox (
  id              INTEGER PRIMARY KEY,
  kind            TEXT    NOT NULL CHECK (kind IN ('firing', 'repeat', 'resolved', 'mute_expired', 'digest')),
  incident_id     TEXT,                       -- value only; NULL for a digest that spans incidents
  channel_id      TEXT    NOT NULL,
  group_key       TEXT,                       -- host id: messages with the same key inside group_wait are merged
  payload_json    TEXT    NOT NULL CHECK (json_valid(payload_json)),  -- rendered content, never secrets
  state           TEXT    NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'held', 'sent', 'failed', 'dropped')),
  attempts        INTEGER NOT NULL DEFAULT 0,
  next_attempt_at INTEGER NOT NULL,
  hold_until      INTEGER,                    -- state='held': release time (digest_time)
  held_since      INTEGER,                    -- kind='mute_expired': the incidents.held_since being released
  created_at      INTEGER NOT NULL DEFAULT (unixepoch()),
  sent_at         INTEGER,
  last_error      TEXT,
  CHECK (state <> 'held' OR hold_until IS NOT NULL),
  CHECK ((kind = 'mute_expired') = (held_since IS NOT NULL) AND (kind <> 'mute_expired' OR incident_id IS NOT NULL))
) STRICT;
CREATE INDEX idx_outbox_due  ON notification_outbox(next_attempt_at) WHERE state = 'pending';
CREATE INDEX idx_outbox_held ON notification_outbox(hold_until)      WHERE state = 'held';
CREATE INDEX idx_outbox_done ON notification_outbox(created_at)      WHERE state IN ('sent', 'failed', 'dropped');
CREATE UNIQUE INDEX uq_outbox_mute_expired ON notification_outbox(incident_id, channel_id, held_since) WHERE kind = 'mute_expired';

ALTER TABLE check_state ADD COLUMN tls_not_after INTEGER;
