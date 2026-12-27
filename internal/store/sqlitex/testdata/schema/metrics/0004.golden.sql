== index idx_hub_events_host
CREATE INDEX idx_hub_events_host ON hub_events(host_id, ts DESC) WHERE host_id IS NOT NULL
== index idx_hub_events_ts
CREATE INDEX idx_hub_events_ts   ON hub_events(ts DESC)
== index idx_outbox_done
CREATE INDEX idx_outbox_done ON notification_outbox(created_at)      WHERE state IN ('sent', 'failed', 'dropped')
== index idx_outbox_due
CREATE INDEX idx_outbox_due  ON notification_outbox(next_attempt_at) WHERE state = 'pending'
== index idx_outbox_held
CREATE INDEX idx_outbox_held ON notification_outbox(hold_until)      WHERE state = 'held'
== index uq_host_samples_identity
CREATE UNIQUE INDEX uq_host_samples_identity ON host_samples(host_id, agent_ts, coalesce(uptime_seconds, -1))
== index uq_outbox_mute_expired
CREATE UNIQUE INDEX uq_outbox_mute_expired ON notification_outbox(incident_id, channel_id, held_since) WHERE kind = 'mute_expired'
== table check_results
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
) STRICT, WITHOUT ROWID
== table check_rollups_1h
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
) STRICT, WITHOUT ROWID
== table check_state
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
, tls_not_after INTEGER) STRICT, WITHOUT ROWID
== table host_disks_1m
CREATE TABLE host_disks_1m (
  host_id     TEXT    NOT NULL,
  mount       TEXT    NOT NULL CHECK (length(mount) BETWEEN 1 AND 255),
  ts          INTEGER NOT NULL,        -- minute start
  used_bytes  INTEGER NOT NULL,
  total_bytes INTEGER NOT NULL CHECK (total_bytes > 0), free_bytes INTEGER, used_pct REAL GENERATED ALWAYS AS
  (coalesce(100.0 * used_bytes / nullif(used_bytes + coalesce(free_bytes, total_bytes - used_bytes), 0), 0)) VIRTUAL,
  PRIMARY KEY (host_id, mount, ts)
) STRICT, WITHOUT ROWID
== table host_presence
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
) STRICT, WITHOUT ROWID
== table host_rollups_1h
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
) STRICT, WITHOUT ROWID
== table host_rollups_1m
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
) STRICT, WITHOUT ROWID
== table host_samples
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
) STRICT, WITHOUT ROWID
== table hub_events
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
) STRICT
== table metrics_meta
CREATE TABLE metrics_meta (
  key        TEXT PRIMARY KEY CHECK (length(key) BETWEEN 1 AND 100),
  value      TEXT NOT NULL,
  updated_at INTEGER NOT NULL DEFAULT (unixepoch())
) STRICT, WITHOUT ROWID
== table notification_outbox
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
) STRICT
== table schema_migrations
CREATE TABLE schema_migrations (
  version     INTEGER PRIMARY KEY CHECK (version > 0),
  name        TEXT    NOT NULL,
  checksum    TEXT    NOT NULL CHECK (length(checksum) = 64),
  app_version TEXT    NOT NULL,
  applied_at  INTEGER NOT NULL DEFAULT (unixepoch()),
  duration_ms INTEGER NOT NULL DEFAULT 0
) STRICT
