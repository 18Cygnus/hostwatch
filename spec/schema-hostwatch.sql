-- ============================================================================
-- hostwatch.db  |  hostwatch v0.1  |  migration 0001_init  (baseline)
--
-- Holds configuration and state: hosts, users, sessions, alert model,
-- incidents, settings, backup metadata. This file IS backed up (VACUUM INTO).
-- Samples, rollups, check results, presence and the notification outbox live
-- in metrics.db (schema-metrics.sql). There are NO foreign keys across files.
--
-- Conventions
--   * All tables are STRICT (needs SQLite >= 3.37; the hub refuses to start on
--     an older engine). unixepoch() and the JSON functions need >= 3.38.
--   * Timestamps: INTEGER, Unix epoch SECONDS, UTC. Column names end in _at.
--     Durations end in _seconds / _minutes / _hours / _days.
--   * IDs: TEXT = 3-letter prefix + "_" + 26-char ULID (length 30).
--     Prefixes from the brief: hst_ usr_ chk_ rul_ inc_ chn_ tok_ ses_ inv_ bkp_
--     Additions (see 02-data-model.md): grp_ tag_ sil_ mnt_ aud_ iev_
--     tok_ is shared by enrollment_tokens and api_tokens.
--   * Booleans: INTEGER 0/1 with CHECK.
--   * Hashed secrets: lowercase hex SHA-256 (64 chars) of a 256-bit random
--     token (prefix hwe_/hwa_/hwt_/hwi_ + 43 base64url chars; token_prefix
--     columns keep the first 8 characters). Tokens are high entropy, so a fast hash is correct for them.
--     Passwords use argon2id (PHC string).
--   * Encrypted secrets: BLOB in the format
--       0x01 || key_id(8 bytes) || nonce(24 bytes) || ciphertext||tag
--     (XChaCha20-Poly1305, AAD = "<table>.<column>.<row id>"). The master-key
--     fingerprint is repeated in a plain *key_id TEXT column so the app can
--     find rows that need re-entry without decrypting.
--   * The migration runner applies this file in ONE transaction, except the
--     PRAGMA prelude, which connection setup runs (journal_mode cannot change
--     inside a transaction). The runner inserts the schema_migrations row
--     itself (version 1, checksum = sha256 of this file). Do not split the file
--     on ';' (triggers contain semicolons); use the driver's multi-statement
--     Exec.
-- ============================================================================

-- ---- connection prelude (run on EVERY new connection) ----------------------
-- application_id = 'HWDB' (0x48574442). `hw restore` refuses a file
-- with another application_id. journal_mode=WAL persists in the file; the other
-- PRAGMAs are per connection.
PRAGMA application_id = 1213678658;
PRAGMA journal_mode = WAL;
PRAGMA synchronous = FULL;        -- config writes are rare; keep them durable
PRAGMA foreign_keys = ON;
PRAGMA busy_timeout = 5000;       -- ms; waiters block instead of failing
PRAGMA wal_autocheckpoint = 1000; -- pages
PRAGMA journal_size_limit = 67108864; -- 64 MiB cap on the -wal file after a checkpoint
PRAGMA temp_store = MEMORY;
PRAGMA cache_size = -4096;        -- 4 MiB

-- ---- 0. migrations ---------------------------------------------------------
CREATE TABLE schema_migrations (
  version     INTEGER PRIMARY KEY CHECK (version > 0),
  name        TEXT    NOT NULL,
  checksum    TEXT    NOT NULL CHECK (length(checksum) = 64), -- sha256 hex of the migration file
  app_version TEXT    NOT NULL,
  applied_at  INTEGER NOT NULL DEFAULT (unixepoch()),
  duration_ms INTEGER NOT NULL DEFAULT 0
) STRICT;

-- ---- 1. users, sessions, invites, API tokens, audit ------------------------
CREATE TABLE users (
  id                  TEXT PRIMARY KEY CHECK (id GLOB 'usr_*' AND length(id) = 30),
  email               TEXT NOT NULL UNIQUE
                      CHECK (email = lower(email) AND length(email) BETWEEN 3 AND 254 AND instr(email, '@') > 1),
  display_name        TEXT NOT NULL CHECK (length(display_name) BETWEEN 1 AND 100),
  role                TEXT NOT NULL CHECK (role IN ('admin', 'viewer')),
  -- argon2id PHC string. NULL = no local password (reserved for OIDC later);
  -- a user with NULL here cannot log in with a password.
  password_hash       TEXT CHECK (password_hash IS NULL OR password_hash GLOB '$argon2id$*'),
  password_changed_at INTEGER,
  disabled_at         INTEGER,                 -- NULL = active
  created_via         TEXT NOT NULL CHECK (created_via IN ('bootstrap', 'invite', 'cli')),
  created_by          TEXT REFERENCES users(id) ON DELETE SET NULL,
  created_at          INTEGER NOT NULL DEFAULT (unixepoch()),
  updated_at          INTEGER NOT NULL DEFAULT (unixepoch()),
  last_login_at       INTEGER,
  onboarding_dismissed_at INTEGER              -- first-steps checklist hidden for this user (FR-SETUP-06)
) STRICT;

-- Invariant: at least one active admin must always exist (defence in depth;
-- the app also checks inside the same transaction).
CREATE TRIGGER users_keep_last_admin_on_update
BEFORE UPDATE OF role, disabled_at ON users
WHEN OLD.role = 'admin' AND OLD.disabled_at IS NULL
 AND (NEW.role <> 'admin' OR NEW.disabled_at IS NOT NULL)
 AND (SELECT count(*) FROM users WHERE role = 'admin' AND disabled_at IS NULL AND id <> OLD.id) = 0
BEGIN
  SELECT RAISE(ABORT, 'hostwatch:last_admin');
END;

CREATE TRIGGER users_keep_last_admin_on_delete
BEFORE DELETE ON users
WHEN OLD.role = 'admin' AND OLD.disabled_at IS NULL
 AND (SELECT count(*) FROM users WHERE role = 'admin' AND disabled_at IS NULL AND id <> OLD.id) = 0
BEGIN
  SELECT RAISE(ABORT, 'hostwatch:last_admin');
END;

CREATE TABLE sessions (
  id             TEXT PRIMARY KEY CHECK (id GLOB 'ses_*' AND length(id) = 30), -- public handle shown in "my sessions"
  user_id        TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  token_hash     TEXT NOT NULL UNIQUE CHECK (length(token_hash) = 64), -- sha256 of the cookie value; the value itself is never stored
  csrf_token     TEXT NOT NULL CHECK (length(csrf_token) >= 32),       -- not a credential; useless without the cookie
  created_at     INTEGER NOT NULL DEFAULT (unixepoch()),
  last_seen_at   INTEGER NOT NULL DEFAULT (unixepoch()),               -- updated at most once per 5 minutes
  expires_at     INTEGER NOT NULL,                                     -- absolute expiry
  revoked_at     INTEGER,
  revoked_reason TEXT CHECK (revoked_reason IS NULL OR revoked_reason IN
                 ('logout', 'admin', 'password_change', 'user_disabled', 'restore')),
  ip             TEXT,
  user_agent     TEXT CHECK (user_agent IS NULL OR length(user_agent) <= 256),
  CHECK (revoked_reason IS NULL OR revoked_at IS NOT NULL)
) STRICT;
CREATE INDEX idx_sessions_user    ON sessions(user_id, revoked_at);
CREATE INDEX idx_sessions_expires ON sessions(expires_at);

CREATE TABLE invites (
  id           TEXT PRIMARY KEY CHECK (id GLOB 'inv_*' AND length(id) = 30),
  token_hash   TEXT NOT NULL UNIQUE CHECK (length(token_hash) = 64),
  token_prefix TEXT NOT NULL,                       -- first characters, safe to display
  email        TEXT CHECK (email IS NULL OR email = lower(email)), -- label only; no mail is sent
  role         TEXT NOT NULL CHECK (role IN ('admin', 'viewer')),
  created_by   TEXT REFERENCES users(id) ON DELETE SET NULL,
  created_at   INTEGER NOT NULL DEFAULT (unixepoch()),
  expires_at   INTEGER NOT NULL,
  used_at      INTEGER,
  used_by      TEXT REFERENCES users(id) ON DELETE SET NULL,
  revoked_at   INTEGER,
  CHECK (used_at IS NULL OR revoked_at IS NULL)
) STRICT;
CREATE INDEX idx_invites_expires ON invites(expires_at);

CREATE TABLE api_tokens (
  id           TEXT PRIMARY KEY CHECK (id GLOB 'tok_*' AND length(id) = 30),
  user_id      TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  name         TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 100),
  token_hash   TEXT NOT NULL UNIQUE CHECK (length(token_hash) = 64),
  token_prefix TEXT NOT NULL,
  -- A viewer cannot create a 'write' token: the API rejects it with
  -- 403 scope_exceeds_role (FR-AUTH-07). Effective scope = min(scope, user's
  -- CURRENT role), so an admin's 'write' token behaves as 'read' after a later
  -- demotion to viewer. A role change never widens it.
  scope        TEXT NOT NULL CHECK (scope IN ('read', 'write')),
  expires_at   INTEGER,                              -- NULL = no expiry
  last_used_at INTEGER,
  revoked_at   INTEGER,
  created_at   INTEGER NOT NULL DEFAULT (unixepoch())
) STRICT;
CREATE INDEX idx_api_tokens_user ON api_tokens(user_id);

CREATE TABLE audit_events (
  id            TEXT PRIMARY KEY CHECK (id GLOB 'aud_*' AND length(id) = 30),
  ts            INTEGER NOT NULL DEFAULT (unixepoch()),
  actor_user_id TEXT REFERENCES users(id) ON DELETE SET NULL,
  actor_label   TEXT NOT NULL,        -- e-mail snapshot, 'cli', 'system', 'agent:hst_...'
  action        TEXT NOT NULL CHECK (action GLOB '*.*'), -- dotted, e.g. 'user.login', 'host.delete', 'authz.denied'
  target_type   TEXT,
  target_id     TEXT,
  outcome       TEXT NOT NULL DEFAULT 'ok' CHECK (outcome IN ('ok', 'denied', 'error')),
  ip            TEXT,
  meta_json     TEXT NOT NULL DEFAULT '{}'
                CHECK (json_valid(meta_json) AND json_type(meta_json) = 'object') -- never contains secrets
) STRICT;
CREATE INDEX idx_audit_ts     ON audit_events(ts);
CREATE INDEX idx_audit_actor  ON audit_events(actor_user_id, ts);
CREATE INDEX idx_audit_target ON audit_events(target_type, target_id, ts);

-- ---- 2. inventory: groups, tags, enrollment, hosts -------------------------
CREATE TABLE groups (
  id         TEXT PRIMARY KEY CHECK (id GLOB 'grp_*' AND length(id) = 30),
  name       TEXT NOT NULL UNIQUE COLLATE NOCASE CHECK (length(name) BETWEEN 1 AND 60),
  sort_order INTEGER NOT NULL DEFAULT 0,
  is_system  INTEGER NOT NULL DEFAULT 0 CHECK (is_system IN (0, 1)), -- system groups cannot be renamed or deleted
  created_at INTEGER NOT NULL DEFAULT (unixepoch())
) STRICT;

CREATE TABLE tags (
  id         TEXT PRIMARY KEY CHECK (id GLOB 'tag_*' AND length(id) = 30),
  name       TEXT NOT NULL UNIQUE CHECK (length(name) BETWEEN 1 AND 32 AND name NOT GLOB '*[^a-z0-9-]*'), -- FR-HOST-02
  color      TEXT CHECK (color IS NULL OR color GLOB '#[0-9a-fA-F][0-9a-fA-F][0-9a-fA-F][0-9a-fA-F][0-9a-fA-F][0-9a-fA-F]'),
  created_at INTEGER NOT NULL DEFAULT (unixepoch())
) STRICT;

CREATE TABLE enrollment_tokens (
  id                   TEXT PRIMARY KEY CHECK (id GLOB 'tok_*' AND length(id) = 30),
  label                TEXT NOT NULL DEFAULT '' CHECK (length(label) <= 100),
  token_hash           TEXT NOT NULL UNIQUE CHECK (length(token_hash) = 64),
  token_prefix         TEXT NOT NULL,
  default_group_id     TEXT REFERENCES groups(id) ON DELETE SET NULL, -- NULL = Ungrouped
  -- JSON array of tag ids applied to hosts created with this token. Stale ids
  -- (deleted tags) are ignored at enroll time.
  default_tag_ids_json TEXT NOT NULL DEFAULT '[]'
                       CHECK (json_valid(default_tag_ids_json) AND json_type(default_tag_ids_json) = 'array'),
  auto_ping            INTEGER NOT NULL DEFAULT 0 CHECK (auto_ping IN (0, 1)), -- create an icmp check for each new host
  expires_at           INTEGER NOT NULL,           -- created_at + 900 | 3600 | 86400 (admin's choice, default 3600)
  revoked_at           INTEGER,
  use_count            INTEGER NOT NULL DEFAULT 0 CHECK (use_count >= 0),
  last_used_at         INTEGER,
  created_by           TEXT REFERENCES users(id) ON DELETE SET NULL,
  created_at           INTEGER NOT NULL DEFAULT (unixepoch())
) STRICT;
CREATE INDEX idx_enroll_expires ON enrollment_tokens(expires_at);

CREATE TABLE hosts (
  id                     TEXT PRIMARY KEY CHECK (id GLOB 'hst_*' AND length(id) = 30),
  name                   TEXT NOT NULL UNIQUE COLLATE NOCASE
                         CHECK (length(name) BETWEEN 1 AND 63 AND name NOT GLOB '*[^a-z0-9.-]*'),
  role                   TEXT CHECK (role IS NULL OR length(role) <= 100),         -- free text, e.g. 'PostgreSQL 16'
  provider               TEXT CHECK (provider IS NULL OR length(provider) <= 60),  -- free text in v0.1
  region                 TEXT CHECK (region IS NULL OR length(region) <= 60),      -- free text in v0.1
  group_id               TEXT NOT NULL DEFAULT 'grp_01JFSEED000000000000000101'    -- 'Ungrouped'
                         REFERENCES groups(id) ON DELETE RESTRICT,
  address                TEXT CHECK (address IS NULL OR length(address) <= 255),   -- display address (IP or DNS name); admin-editable
  os                     TEXT,                -- e.g. 'Ubuntu 24.04' (reported by the agent)
  arch                   TEXT CHECK (arch IS NULL OR arch IN ('amd64', 'arm64', 'armv7', 'other')),
  cores                  INTEGER CHECK (cores IS NULL OR cores > 0),
  ram_total_bytes        INTEGER CHECK (ram_total_bytes IS NULL OR ram_total_bytes > 0),
  disk_total_bytes       INTEGER CHECK (disk_total_bytes IS NULL OR disk_total_bytes > 0), -- sum of real filesystems at enroll
  agent_version          TEXT,
  notes                  TEXT CHECK (notes IS NULL OR length(notes) <= 2000),
  agent_secret_hash      TEXT NOT NULL UNIQUE CHECK (length(agent_secret_hash) = 64),
  agent_revoked_at       INTEGER,             -- RESERVED for ADR-0031 (Proposed, owner question). Unused in v0.1: no endpoint sets it.
  paused_at              INTEGER,             -- non-NULL: no presence/metric alerts, excluded from KPIs
  created_via_token_id   TEXT REFERENCES enrollment_tokens(id) ON DELETE SET NULL,
  created_at             INTEGER NOT NULL DEFAULT (unixepoch()),  -- = enrollment time
  updated_at             INTEGER NOT NULL DEFAULT (unixepoch())
) STRICT;
CREATE INDEX idx_hosts_group ON hosts(group_id);

CREATE TABLE host_tags (
  host_id    TEXT NOT NULL REFERENCES hosts(id) ON DELETE CASCADE,
  tag_id     TEXT NOT NULL REFERENCES tags(id)  ON DELETE CASCADE,
  created_at INTEGER NOT NULL DEFAULT (unixepoch()),
  PRIMARY KEY (host_id, tag_id)
) STRICT, WITHOUT ROWID;
CREATE INDEX idx_host_tags_tag ON host_tags(tag_id);

-- ---- 3. notification channels ----------------------------------------------
CREATE TABLE notification_channels (
  id                 TEXT PRIMARY KEY CHECK (id GLOB 'chn_*' AND length(id) = 30),
  name               TEXT NOT NULL UNIQUE COLLATE NOCASE CHECK (length(name) BETWEEN 1 AND 100),
  -- v0.1 types only. email, pushover, gotify arrive with a table-rebuild migration.
  type               TEXT NOT NULL CHECK (type IN ('ntfy', 'telegram', 'webhook')),
  -- Encrypted JSON object with the whole provider config (URLs, topic, tokens,
  -- chat id, header secret). NULL only while needs_reentry = 1.
  config_enc         BLOB,
  key_id             TEXT,                          -- master-key fingerprint used for config_enc
  needs_reentry      INTEGER NOT NULL DEFAULT 0 CHECK (needs_reentry IN (0, 1)),
  summary            TEXT NOT NULL DEFAULT '',      -- NON-secret hint shown to viewers, e.g. 'ntfy.sh', 'Telegram'
  -- JSON object field name -> last 4 characters of each secret field, so the UI
  -- can show "filled, ends in ab12". Never the whole value.
  secret_hints_json  TEXT NOT NULL DEFAULT '{}'
                     CHECK (json_valid(secret_hints_json) AND json_type(secret_hints_json) = 'object'),
  enabled            INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
  -- JSON array, subset of ["wake","today"]: rules of those urgencies are bound
  -- to this channel at creation time and it is pre-selected on new rules.
  default_urgencies  TEXT NOT NULL DEFAULT '[]'
                     CHECK (json_valid(default_urgencies) AND json_type(default_urgencies) = 'array'),
  owner_user_id      TEXT REFERENCES users(id) ON DELETE SET NULL,  -- NULL = owned by the hub (always, in v0.1)
  last_test_at       INTEGER,
  last_test_ok       INTEGER CHECK (last_test_ok IS NULL OR last_test_ok IN (0, 1)),
  last_success_at    INTEGER,                       -- last successful test or delivery
  last_error         TEXT,                          -- error of the last attempt (test or delivery); NULL after a success
  last_error_at      INTEGER,
  created_by         TEXT REFERENCES users(id) ON DELETE SET NULL,
  created_at         INTEGER NOT NULL DEFAULT (unixepoch()),
  updated_at         INTEGER NOT NULL DEFAULT (unixepoch()),
  CHECK (config_enc IS NOT NULL OR needs_reentry = 1)
) STRICT;

-- ---- 4. uptime checks ------------------------------------------------------
CREATE TABLE checks (
  id                 TEXT PRIMARY KEY CHECK (id GLOB 'chk_*' AND length(id) = 30),
  name               TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 100),
  type               TEXT NOT NULL CHECK (type IN ('http', 'tcp', 'icmp')),  -- UI label for icmp: "Ping"
  -- http: full URL; tcp: host:port; icmp: host or IP. The SSRF policy is
  -- enforced in the app at connect time; the DB only guards the http scheme.
  target             TEXT NOT NULL CHECK (length(target) BETWEEN 1 AND 2048),
  host_id            TEXT REFERENCES hosts(id) ON DELETE SET NULL,
  removed_host_name  TEXT,   -- set by trigger when the bound host is deleted ("host removed" in the UI)
  group_id           TEXT NOT NULL DEFAULT 'grp_01JFSEED000000000000000100'   -- 'External'
                     REFERENCES groups(id) ON DELETE RESTRICT,
  interval_seconds   INTEGER NOT NULL DEFAULT 60 CHECK (interval_seconds IN (30, 60, 300)),
  timeout_seconds    INTEGER NOT NULL DEFAULT 10 CHECK (timeout_seconds BETWEEN 1 AND 60),
  retries            INTEGER NOT NULL DEFAULT 2 CHECK (retries BETWEEN 0 AND 5),  -- extra attempts inside ONE run, 2 s apart
  http_method        TEXT NOT NULL DEFAULT 'GET' CHECK (http_method IN ('GET', 'HEAD')),
  expected_status    TEXT NOT NULL DEFAULT '200-399',  -- 'a-b' or comma list such as '200,204'
  keyword            TEXT CHECK (keyword IS NULL OR length(keyword) <= 200), -- must appear in the first 1 MiB of the body
  max_redirects      INTEGER NOT NULL DEFAULT 5 CHECK (max_redirects BETWEEN 0 AND 5),
  verify_tls         INTEGER NOT NULL DEFAULT 1 CHECK (verify_tls IN (0, 1)),
  slow_ms            INTEGER CHECK (slow_ms IS NULL OR slow_ms > 0),  -- slower than this = 'slow' (UI warn)
  auto_created       INTEGER NOT NULL DEFAULT 0 CHECK (auto_created IN (0, 1)), -- made by the enrollment token's auto_ping
  paused_at          INTEGER,             -- non-NULL: not probed, shown under the Paused tab
  created_by         TEXT REFERENCES users(id) ON DELETE SET NULL,
  created_at         INTEGER NOT NULL DEFAULT (unixepoch()),  -- the UI's "born at"
  updated_at         INTEGER NOT NULL DEFAULT (unixepoch()),
  CHECK (timeout_seconds < interval_seconds),
  CHECK (type <> 'http' OR target GLOB 'http://*' OR target GLOB 'https://*')
) STRICT;
CREATE INDEX idx_checks_host  ON checks(host_id);
CREATE INDEX idx_checks_group ON checks(group_id);

-- Remember the host name for the UI after the host row is gone. BEFORE DELETE
-- runs before the ON DELETE SET NULL action clears checks.host_id.
CREATE TRIGGER hosts_remember_name_for_checks
BEFORE DELETE ON hosts
BEGIN
  UPDATE checks SET removed_host_name = OLD.name WHERE host_id = OLD.id;
END;

-- ---- 5. alert rules, bindings, silences, maintenance -----------------------
CREATE TABLE alert_rules (
  id                    TEXT PRIMARY KEY CHECK (id GLOB 'rul_*' AND length(id) = 30),
  preset_key            TEXT UNIQUE,   -- stable key of a seeded preset; NULL for user-made rules
  name                  TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 100),
  kind                  TEXT NOT NULL CHECK (kind IN
                        ('host_offline', 'check_failing', 'metric_threshold', 'disk_forecast',
                         'cert_expiry', 'host_rebooted', 'backup_stale')),
  urgency               TEXT NOT NULL CHECK (urgency IN ('wake', 'today', 'log')),
  enabled               INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
  is_system             INTEGER NOT NULL DEFAULT 0 CHECK (is_system IN (0, 1)),  -- cannot be deleted (backup_stale)
  scope_type            TEXT NOT NULL DEFAULT 'all' CHECK (scope_type IN ('all', 'group', 'host', 'check', 'hub')),
  scope_id              TEXT,          -- polymorphic (grp_/hst_/chk_); NULL for 'all' and 'hub'
  -- Kind-specific parameters (thresholds, clear level, windows). Shapes are
  -- listed in 02-data-model.md section 5.2. Validated by the app.
  params_json           TEXT NOT NULL DEFAULT '{}'
                        CHECK (json_valid(params_json) AND json_type(params_json) = 'object'),
  for_seconds           INTEGER NOT NULL DEFAULT 0 CHECK (for_seconds BETWEEN 0 AND 7200), -- pending period
  remind_every_seconds  INTEGER NOT NULL DEFAULT 14400 CHECK (remind_every_seconds BETWEEN 0 AND 604800), -- 0 = never
  notify_on_clear       INTEGER NOT NULL DEFAULT 1 CHECK (notify_on_clear IN (0, 1)),
  -- 1: missing data from a host in scope is NOT treated as a condition for this
  -- rule (for hosts that are switched off often).
  ignore_no_data        INTEGER NOT NULL DEFAULT 0 CHECK (ignore_no_data IN (0, 1)),
  runbook               TEXT NOT NULL DEFAULT '' CHECK (length(runbook) <= 4000), -- plain text; lines starting with '- ' are steps
  safety                INTEGER NOT NULL DEFAULT 0 CHECK (safety IN (0, 1)),       -- safety rule: no "never fired" badge
  health                TEXT NOT NULL DEFAULT 'ok' CHECK (health IN ('ok', 'broken', 'no_data')),
  health_message        TEXT,
  created_by            TEXT REFERENCES users(id) ON DELETE SET NULL,
  created_at            INTEGER NOT NULL DEFAULT (unixepoch()),
  updated_by            TEXT REFERENCES users(id) ON DELETE SET NULL,
  updated_at            INTEGER NOT NULL DEFAULT (unixepoch()),
  CHECK ((scope_type IN ('all', 'hub') AND scope_id IS NULL)
      OR (scope_type IN ('group', 'host', 'check') AND scope_id IS NOT NULL)),
  CHECK ((kind = 'backup_stale' AND scope_type = 'hub')
      OR (kind IN ('check_failing', 'cert_expiry') AND scope_type IN ('all', 'group', 'host', 'check'))
      OR (kind IN ('host_offline', 'metric_threshold', 'disk_forecast', 'host_rebooted')
          AND scope_type IN ('all', 'group', 'host')))
) STRICT;
CREATE INDEX idx_rules_enabled ON alert_rules(enabled, kind);

-- A rule whose scope target disappears is switched off and flagged broken,
-- never deleted silently.
CREATE TRIGGER rules_scope_host_deleted AFTER DELETE ON hosts
BEGIN
  UPDATE alert_rules SET enabled = 0, health = 'broken', health_message = 'scope host deleted', updated_at = unixepoch()
   WHERE scope_type = 'host' AND scope_id = OLD.id;
END;
CREATE TRIGGER rules_scope_group_deleted AFTER DELETE ON groups
BEGIN
  UPDATE alert_rules SET enabled = 0, health = 'broken', health_message = 'scope group deleted', updated_at = unixepoch()
   WHERE scope_type = 'group' AND scope_id = OLD.id;
END;
CREATE TRIGGER rules_scope_check_deleted AFTER DELETE ON checks
BEGIN
  UPDATE alert_rules SET enabled = 0, health = 'broken', health_message = 'scope check deleted', updated_at = unixepoch()
   WHERE scope_type = 'check' AND scope_id = OLD.id;
END;

CREATE TABLE alert_rule_channels (
  rule_id    TEXT NOT NULL REFERENCES alert_rules(id)           ON DELETE CASCADE,
  channel_id TEXT NOT NULL REFERENCES notification_channels(id) ON DELETE CASCADE,
  created_at INTEGER NOT NULL DEFAULT (unixepoch()),
  PRIMARY KEY (rule_id, channel_id)
) STRICT, WITHOUT ROWID;
CREATE INDEX idx_arc_channel ON alert_rule_channels(channel_id);

-- The incident row is also the PERSISTED firing state of an alert instance:
-- (rule, subject) is firing exactly while a row with status 'open' or 'ack'
-- exists for its dedup_key. 'pending' lives in memory and restarts from zero.
CREATE TABLE incidents (
  id                 TEXT PRIMARY KEY CHECK (id GLOB 'inc_*' AND length(id) = 30),
  rule_id            TEXT REFERENCES alert_rules(id) ON DELETE SET NULL,
  rule_name          TEXT NOT NULL,   -- snapshot, survives rule deletion
  rule_kind          TEXT NOT NULL,
  urgency            TEXT NOT NULL CHECK (urgency IN ('wake', 'today', 'log')),
  -- wake -> crit; today and log -> warn. Rows with urgency 'log' are timeline
  -- only: never pushed, hidden from the Incidents inbox and the sidebar badge.
  severity           TEXT NOT NULL CHECK (severity IN ('crit', 'warn')),
  -- One ACTIVE incident per (rule, subject): enforced by uq_incidents_active.
  dedup_key          TEXT NOT NULL,   -- '<rule_id>|host:<hst_id>' / '<rule_id>|check:<chk_id>' / '<rule_id>|hub'
  subject_type       TEXT NOT NULL CHECK (subject_type IN ('host', 'check', 'hub')),
  host_id            TEXT REFERENCES hosts(id)  ON DELETE SET NULL,
  host_name          TEXT,            -- snapshot
  check_id           TEXT REFERENCES checks(id) ON DELETE SET NULL,  -- non-NULL only for alerts that come from a check
  check_name         TEXT,            -- snapshot
  status             TEXT NOT NULL DEFAULT 'open' CHECK (status IN ('open', 'ack', 'resolved')),
  title              TEXT NOT NULL CHECK (length(title) <= 120),  -- 'edge-sg-02 stopped reporting'
  lede               TEXT NOT NULL DEFAULT '',                    -- one impact sentence
  metric_key         TEXT,            -- 'heartbeat', 'cpu', 'mem_available', 'disk', 'check_latency_ms', ...
  metric_label       TEXT,            -- chart title, e.g. 'Heartbeats per minute'
  threshold          REAL,
  observed_value     REAL,
  note               TEXT,            -- chart note, e.g. 'Expected 4 per minute'
  runbook_snapshot   TEXT NOT NULL DEFAULT '',  -- rule.runbook at open time
  runbook_checked_json TEXT NOT NULL DEFAULT '[]'
                     CHECK (json_valid(runbook_checked_json) AND json_type(runbook_checked_json) = 'array'), -- checked step indexes, shared by all users
  in_maintenance     INTEGER NOT NULL DEFAULT 0 CHECK (in_maintenance IN (0, 1)), -- opened inside a maintenance window
  opened_at          INTEGER NOT NULL DEFAULT (unixepoch()),
  acked_at           INTEGER,
  acked_by           TEXT REFERENCES users(id) ON DELETE SET NULL,
  resolved_at        INTEGER,
  resolved_by        TEXT REFERENCES users(id) ON DELETE SET NULL,  -- NULL when the system resolved it
  resolve_reason     TEXT CHECK (resolve_reason IS NULL OR resolve_reason IN
                     ('recovered', 'manual', 'host_deleted', 'check_deleted', 'host_paused',
                      'check_paused', 'rule_disabled', 'rule_deleted', 'out_of_scope')),
  -- 1: closed by hand while the condition was still true. The engine must see the
  -- condition clear once before it may open a new incident for this dedup_key.
  manual_latch       INTEGER NOT NULL DEFAULT 0 CHECK (manual_latch IN (0, 1)),
  reopened_count     INTEGER NOT NULL DEFAULT 0,
  notify_count       INTEGER NOT NULL DEFAULT 0,
  last_notified_at   INTEGER,
  next_repeat_at     INTEGER,         -- NULL = no reminder scheduled (acknowledged, or remind_every = 0)
  -- Set when a notification was withheld because of a silence or maintenance
  -- window; cleared when the held notification is sent. While set and no silence
  -- or window covers the incident any more, the engine sends exactly one
  -- 'mute_expired' notification (FR-ALERT-08 and FR-ALERT-09).
  held_since         INTEGER,
  CHECK ((urgency = 'wake' AND severity = 'crit') OR (urgency IN ('today', 'log') AND severity = 'warn')),
  CHECK (status <> 'resolved' OR (resolved_at IS NOT NULL AND resolve_reason IS NOT NULL)),
  CHECK (status <> 'ack' OR acked_at IS NOT NULL)
) STRICT;
-- Dedup: at most one open or acknowledged incident per rule+subject.
CREATE UNIQUE INDEX uq_incidents_active ON incidents(dedup_key) WHERE status IN ('open', 'ack');
CREATE INDEX idx_incidents_inbox  ON incidents(status, severity, opened_at DESC);
CREATE INDEX idx_incidents_host   ON incidents(host_id, opened_at DESC);
CREATE INDEX idx_incidents_check  ON incidents(check_id, opened_at DESC);
CREATE INDEX idx_incidents_rule   ON incidents(rule_id, opened_at DESC);
CREATE INDEX idx_incidents_repeat ON incidents(next_repeat_at) WHERE next_repeat_at IS NOT NULL;
CREATE INDEX idx_incidents_held   ON incidents(held_since)     WHERE held_since IS NOT NULL;
CREATE INDEX idx_incidents_latch  ON incidents(dedup_key)      WHERE manual_latch = 1;

CREATE TABLE incident_events (
  id            TEXT PRIMARY KEY CHECK (id GLOB 'iev_*' AND length(id) = 30),
  incident_id   TEXT NOT NULL REFERENCES incidents(id) ON DELETE CASCADE,
  ts            INTEGER NOT NULL DEFAULT (unixepoch()),
  type          TEXT NOT NULL CHECK (type IN
                ('opened', 'notified', 'notification_failed', 'repeated', 'acknowledged', 'muted', 'unmuted',
                 'held_back', 'recovered', 'resolved', 'reopened', 'runbook_checked', 'runbook_unchecked',
                 'host_deleted', 'check_deleted', 'note')),
  text          TEXT NOT NULL,                 -- timeline line, e.g. 'Acknowledged by Dimas P.'
  hot           INTEGER NOT NULL DEFAULT 0 CHECK (hot IN (0, 1)),  -- filled dot in the UI timeline
  actor_user_id TEXT REFERENCES users(id) ON DELETE SET NULL,
  actor_label   TEXT,                          -- 'system' or a name snapshot
  channel_id    TEXT REFERENCES notification_channels(id) ON DELETE SET NULL,
  -- 'held_back' events carry {"rule_id","rule_name","host_id","check_id"} of the
  -- inhibited alert. Never contains secrets.
  meta_json     TEXT NOT NULL DEFAULT '{}'
                CHECK (json_valid(meta_json) AND json_type(meta_json) = 'object')
) STRICT;
CREATE INDEX idx_iev_incident ON incident_events(incident_id, ts);

CREATE TABLE silences (
  id            TEXT PRIMARY KEY CHECK (id GLOB 'sil_*' AND length(id) = 30),
  -- Matchers are ANDed; NULL = any. At least one must be set. A silence only
  -- suppresses NOTIFICATIONS: evaluation and incidents continue.
  rule_id       TEXT REFERENCES alert_rules(id) ON DELETE CASCADE,
  host_id       TEXT REFERENCES hosts(id)       ON DELETE CASCADE,
  incident_id   TEXT REFERENCES incidents(id)   ON DELETE CASCADE,
  starts_at     INTEGER NOT NULL DEFAULT (unixepoch()),
  ends_at       INTEGER NOT NULL,            -- computed by the server, never by a client clock
  reason        TEXT CHECK (reason IS NULL OR length(reason) <= 500),
  created_by    TEXT REFERENCES users(id) ON DELETE SET NULL,
  created_at    INTEGER NOT NULL DEFAULT (unixepoch()),
  ended_at      INTEGER,                     -- manual "Unmute now"
  CHECK (ends_at > starts_at),
  CHECK (rule_id IS NOT NULL OR host_id IS NOT NULL OR incident_id IS NOT NULL)
) STRICT;
CREATE INDEX idx_silences_active   ON silences(ends_at) WHERE ended_at IS NULL;
CREATE INDEX idx_silences_rule     ON silences(rule_id);
CREATE INDEX idx_silences_host     ON silences(host_id);
CREATE INDEX idx_silences_incident ON silences(incident_id);

CREATE TABLE maintenance_windows (
  id               TEXT PRIMARY KEY CHECK (id GLOB 'mnt_*' AND length(id) = 30),
  name             TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 100),
  kind             TEXT NOT NULL CHECK (kind IN ('once', 'weekly')),
  -- once
  starts_at        INTEGER,
  ends_at          INTEGER,
  -- weekly: bitmask, bit0 = Monday ... bit6 = Sunday (127 = every day);
  -- start_time and the weekday are read in hub_settings.timezone.
  weekdays         INTEGER CHECK (weekdays IS NULL OR weekdays BETWEEN 1 AND 127),
  start_time       TEXT CHECK (start_time IS NULL OR start_time GLOB '[0-2][0-9]:[0-5][0-9]'),
  duration_minutes INTEGER CHECK (duration_minutes IS NULL OR duration_minutes BETWEEN 1 AND 10080),
  -- {"rules": "*" | ["rul_..."], "hosts": "*" | ["hst_..."], "groups": ["grp_..."]?}
  -- "hosts" and "groups" are ORed. Stale ids match nothing.
  affects_json     TEXT NOT NULL DEFAULT '{"rules":"*","hosts":"*"}'
                   CHECK (json_valid(affects_json) AND json_type(affects_json) = 'object'),
  enabled          INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
  created_by       TEXT REFERENCES users(id) ON DELETE SET NULL,
  created_at       INTEGER NOT NULL DEFAULT (unixepoch()),
  updated_at       INTEGER NOT NULL DEFAULT (unixepoch()),
  CHECK (kind <> 'once'   OR (starts_at IS NOT NULL AND ends_at IS NOT NULL AND ends_at > starts_at)),
  CHECK (kind <> 'weekly' OR (weekdays IS NOT NULL AND start_time IS NOT NULL AND duration_minutes IS NOT NULL))
) STRICT;
CREATE INDEX idx_maint_enabled ON maintenance_windows(enabled, kind);

-- ---- 6. hub settings, secrets, backups -------------------------------------
-- Single row (id = 1).
CREATE TABLE hub_settings (
  id                            INTEGER PRIMARY KEY CHECK (id = 1),
  instance_id                   TEXT NOT NULL DEFAULT (lower(hex(randomblob(16)))), -- random, local only, goes in backup manifests
  public_url                    TEXT CHECK (public_url IS NULL OR public_url GLOB 'http://*' OR public_url GLOB 'https://*'),
  timezone                      TEXT NOT NULL DEFAULT 'UTC',  -- IANA name; schedules, quiet hours, maintenance, digest
  on_call_label                 TEXT CHECK (on_call_label IS NULL OR length(on_call_label) <= 100), -- free text for the incident action bar
  -- first-run setup (one-time code printed to the log or by `hw bootstrap-token`)
  setup_completed_at            INTEGER,                      -- non-NULL closes /api/v1/setup/* permanently
  setup_code_hash               TEXT CHECK (setup_code_hash IS NULL OR length(setup_code_hash) = 64), -- sha256 of the code made by hw bootstrap-token only; the code the hub prints at start stays in memory
  setup_code_expires_at         INTEGER,
  setup_failed_attempts         INTEGER NOT NULL DEFAULT 0,   -- global counter; 10 wrong codes cancel the code
  -- agents and presence
  agent_interval_seconds        INTEGER NOT NULL DEFAULT 15 CHECK (agent_interval_seconds BETWEEN 10 AND 60), -- suggested to agents (FR-AGENT-01)
  enrollment_token_ttl_seconds  INTEGER NOT NULL DEFAULT 3600 CHECK (enrollment_token_ttl_seconds IN (900, 3600, 86400)), -- FR-HOST-03
  startup_grace_intervals       INTEGER NOT NULL DEFAULT 4 CHECK (startup_grace_intervals BETWEEN 0 AND 20),
  restore_grace_seconds         INTEGER NOT NULL DEFAULT 600 CHECK (restore_grace_seconds BETWEEN 0 AND 86400),
  restored_at                   INTEGER,                      -- set by `hw restore`; grace runs until restored_at + restore_grace_seconds
  restored_backup_at            INTEGER,                      -- created_at of the backup that was restored
  max_hosts                     INTEGER NOT NULL DEFAULT 200 CHECK (max_hosts BETWEEN 1 AND 10000),
  allow_private_targets         INTEGER NOT NULL DEFAULT 0 CHECK (allow_private_targets IN (0, 1)), -- SSRF: allow RFC 1918/ULA targets
  -- sessions and invites
  session_idle_hours            INTEGER NOT NULL DEFAULT 168 CHECK (session_idle_hours BETWEEN 1 AND 8760),
  session_absolute_hours        INTEGER NOT NULL DEFAULT 720 CHECK (session_absolute_hours BETWEEN 1 AND 8760),
  invite_ttl_hours              INTEGER NOT NULL DEFAULT 168 CHECK (invite_ttl_hours BETWEEN 1 AND 8760),
  -- notifications (Alertmanager-style batching) and quiet hours (decision A2: default off)
  group_wait_seconds            INTEGER NOT NULL DEFAULT 30  CHECK (group_wait_seconds BETWEEN 0 AND 600),
  group_interval_seconds        INTEGER NOT NULL DEFAULT 300 CHECK (group_interval_seconds BETWEEN 0 AND 86400),
  quiet_enabled                 INTEGER NOT NULL DEFAULT 0 CHECK (quiet_enabled IN (0, 1)),
  quiet_start                   TEXT NOT NULL DEFAULT '23:00' CHECK (quiet_start GLOB '[0-2][0-9]:[0-5][0-9]'),
  quiet_end                     TEXT NOT NULL DEFAULT '07:00' CHECK (quiet_end   GLOB '[0-2][0-9]:[0-5][0-9]'),
  digest_time                   TEXT NOT NULL DEFAULT '08:00' CHECK (digest_time GLOB '[0-2][0-9]:[0-5][0-9]'),
  -- outgoing heartbeat (dead-man switch): GET every 60 s while the hub runs
  heartbeat_url_enc             BLOB,
  heartbeat_key_id              TEXT,
  heartbeat_needs_reentry       INTEGER NOT NULL DEFAULT 0 CHECK (heartbeat_needs_reentry IN (0, 1)),
  -- retention (read by the retention jobs; see 02-data-model.md section 7.4).
  -- Ranges follow NFR-05 of 01-prd.md. 0 = keep forever where the range allows it.
  retention_samples_hours       INTEGER NOT NULL DEFAULT 48  CHECK (retention_samples_hours BETWEEN 6 AND 336),
  retention_disk_points_hours   INTEGER NOT NULL DEFAULT 72  CHECK (retention_disk_points_hours BETWEEN 6 AND 336),
  retention_rollup_1m_days      INTEGER NOT NULL DEFAULT 14  CHECK (retention_rollup_1m_days BETWEEN 1 AND 90),
  retention_rollup_1h_days      INTEGER NOT NULL DEFAULT 90  CHECK (retention_rollup_1h_days BETWEEN 7 AND 730),
  retention_check_results_days  INTEGER NOT NULL DEFAULT 7   CHECK (retention_check_results_days BETWEEN 1 AND 30),
  retention_check_rollups_days  INTEGER NOT NULL DEFAULT 120 CHECK (retention_check_rollups_days BETWEEN 30 AND 730),
  retention_events_days         INTEGER NOT NULL DEFAULT 7   CHECK (retention_events_days BETWEEN 1 AND 90),
  retention_audit_days          INTEGER NOT NULL DEFAULT 365 CHECK (retention_audit_days = 0 OR retention_audit_days >= 90),
  retention_incident_days       INTEGER NOT NULL DEFAULT 365 CHECK (retention_incident_days = 0 OR retention_incident_days >= 30),
  created_at                    INTEGER NOT NULL DEFAULT (unixepoch()),
  updated_at                    INTEGER NOT NULL DEFAULT (unixepoch())
) STRICT;

-- Single row (id = 1). Fingerprint and state of the master key. The key itself
-- is never stored here (it lives in <config dir>/master.key or the env).
CREATE TABLE secret_meta (
  id               INTEGER PRIMARY KEY CHECK (id = 1),
  master_key_id    TEXT,        -- fingerprint of the CURRENT key; NULL until first start finishes
  key_state        TEXT NOT NULL DEFAULT 'ok' CHECK (key_state IN ('ok', 'missing', 'mismatch')),
  known_key_ids    TEXT NOT NULL DEFAULT '[]'
                   CHECK (json_valid(known_key_ids) AND json_type(known_key_ids) = 'array'), -- every fingerprint ever used
  created_at       INTEGER NOT NULL DEFAULT (unixepoch()),
  last_rotated_at  INTEGER,
  last_checked_at  INTEGER
) STRICT;

-- Single row (id = 1).
CREATE TABLE backup_settings (
  id                    INTEGER PRIMARY KEY CHECK (id = 1),
  enabled               INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
  schedule_time         TEXT NOT NULL DEFAULT '03:00' CHECK (schedule_time GLOB '[0-2][0-9]:[0-5][0-9]'), -- daily, hub timezone
  keep_count            INTEGER NOT NULL DEFAULT 14 CHECK (keep_count BETWEEN 1 AND 90),
  local_dir             TEXT NOT NULL DEFAULT 'backups',  -- relative to the data dir, or absolute
  pre_upgrade_enabled   INTEGER NOT NULL DEFAULT 1 CHECK (pre_upgrade_enabled IN (0, 1)),
  stale_after_hours     INTEGER NOT NULL DEFAULT 36 CHECK (stale_after_hours BETWEEN 2 AND 720), -- read by the backup_stale rule
  s3_enabled            INTEGER NOT NULL DEFAULT 0 CHECK (s3_enabled IN (0, 1)),
  s3_endpoint           TEXT,
  s3_bucket             TEXT,
  s3_region             TEXT,
  s3_prefix             TEXT NOT NULL DEFAULT '',
  s3_path_style         INTEGER NOT NULL DEFAULT 0 CHECK (s3_path_style IN (0, 1)),
  s3_access_key         TEXT,               -- key id, not a secret on its own
  s3_secret_enc         BLOB,
  s3_key_id             TEXT,
  s3_needs_reentry      INTEGER NOT NULL DEFAULT 0 CHECK (s3_needs_reentry IN (0, 1)),
  last_success_at       INTEGER,            -- newest backup that finished 'ok' (local copy written and verified)
  last_error            TEXT,
  last_error_at         INTEGER,
  updated_at            INTEGER NOT NULL DEFAULT (unixepoch()),
  CHECK (s3_enabled = 0 OR (s3_endpoint IS NOT NULL AND s3_bucket IS NOT NULL))
) STRICT;

CREATE TABLE backup_runs (
  id               TEXT PRIMARY KEY CHECK (id GLOB 'bkp_*' AND length(id) = 30),
  trigger          TEXT NOT NULL CHECK (trigger IN ('scheduled', 'manual', 'pre_upgrade')),
  status           TEXT NOT NULL CHECK (status IN ('running', 'ok', 'failed')),
  started_at       INTEGER NOT NULL DEFAULT (unixepoch()),
  finished_at      INTEGER,
  size_bytes       INTEGER,                  -- size of the tar.gz
  sha256           TEXT CHECK (sha256 IS NULL OR length(sha256) = 64), -- of the .db inside the archive (manifest.json too)
  app_version      TEXT NOT NULL,
  schema_version   INTEGER NOT NULL,         -- max schema_migrations.version of hostwatch.db at backup time
  master_key_id    TEXT,
  local_path       TEXT,
  local_deleted_at INTEGER,                  -- pruned by the keep_count job
  s3_status        TEXT NOT NULL DEFAULT 'none' CHECK (s3_status IN ('none', 'ok', 'failed')),
  s3_key           TEXT,
  verified_at      INTEGER,                  -- last successful integrity re-check (Verify button)
  requested_by     TEXT REFERENCES users(id) ON DELETE SET NULL, -- NULL for scheduled and pre_upgrade
  error            TEXT,
  CHECK (status <> 'ok' OR (finished_at IS NOT NULL AND sha256 IS NOT NULL AND size_bytes IS NOT NULL))
) STRICT;
CREATE INDEX idx_backup_runs_started ON backup_runs(started_at DESC);
CREATE INDEX idx_backup_runs_status  ON backup_runs(status, finished_at DESC);

-- ---- 6b. disks whose alerts are off (0002) ---------------------------------
CREATE TABLE disk_alerts_off (
  host_id TEXT NOT NULL REFERENCES hosts(id) ON DELETE CASCADE,
  mount   TEXT NOT NULL CHECK (length(mount) > 0),
  off_by  TEXT REFERENCES users(id) ON DELETE SET NULL,
  off_at  INTEGER NOT NULL,
  PRIMARY KEY (host_id, mount)
) STRICT, WITHOUT ROWID;

-- ---- 7. seed data -----------------------------------------------------------
-- Singleton rows.
INSERT INTO hub_settings (id) VALUES (1);
INSERT INTO secret_meta (id) VALUES (1);
INSERT INTO backup_settings (id) VALUES (1);

-- System groups: 'External' holds standalone checks, 'Ungrouped' holds hosts
-- enrolled without an explicit group. Neither can be renamed or deleted.
INSERT INTO groups (id, name, sort_order, is_system) VALUES
('grp_01JFSEED000000000000000100', 'External',  1000, 1),
('grp_01JFSEED000000000000000101', 'Ungrouped', 1001, 1);

-- Preset alert rules (01-prd.md table 4.4). Seed ids use the fixed prefix
-- 01JFSEED; the app finds presets by preset_key, never by id. Because they are
-- seeded by this migration they are created once and never recreated after an
-- admin deletes them. None is bound to a channel yet: creating a channel with a
-- "Default for" binds it to every rule of that urgency (FR-ALERT-11).
INSERT INTO alert_rules (id, preset_key, name, kind, urgency, enabled, is_system, scope_type, params_json, for_seconds, safety, runbook) VALUES
('rul_01JFSEED000000000000000001', 'host_offline',     'Host offline',             'host_offline',     'wake',  1, 0, 'all',
  '{"recover_samples":2}', 180, 0,
  '- Open the provider console and check the VM state' || char(10) || '- Ping the host address from another machine' || char(10) || '- Check that the agent service is running'),
('rul_01JFSEED000000000000000002', 'check_failing',    'Uptime check failing',     'check_failing',    'wake',  1, 0, 'all',
  '{"fail_count":2,"recover_count":2}', 0, 0, ''),
('rul_01JFSEED000000000000000003', 'disk_will_fill',   'Disk will fill',           'disk_forecast',    'wake',  1, 0, 'all',
  '{"horizon_seconds":14400,"min_used_pct":70,"lookback_seconds":21600,"clear_horizon_seconds":28800}', 300, 1, ''),
('rul_01JFSEED000000000000000004', 'disk_almost_full', 'Disk almost full',         'metric_threshold', 'today', 1, 0, 'all',
  '{"metric":"disk","op":"gt","threshold":90,"clear":80,"recover_for_seconds":120}', 120, 0, ''),
('rul_01JFSEED000000000000000005', 'tls_expiring',     'TLS certificate expiring', 'cert_expiry',      'today', 1, 0, 'all',
  '{"days_left":14}', 0, 1, ''),
('rul_01JFSEED000000000000000006', 'backup_stale',     'Backup stale',             'backup_stale',     'today', 1, 1, 'hub',
  '{}', 0, 1,
  '- Open Settings, then Backups, and read the last error' || char(10) || '- Press Back up now and watch the result'),
('rul_01JFSEED000000000000000007', 'cpu_busy',         'CPU busy',                 'metric_threshold', 'log',   1, 0, 'all',
  '{"metric":"cpu","op":"gt","threshold":85,"clear":75,"recover_for_seconds":120}', 600, 0, ''),
('rul_01JFSEED000000000000000008', 'host_rebooted',    'Host rebooted',            'host_rebooted',    'log',   1, 0, 'all',
  '{"uptime_below_seconds":180,"auto_resolve_seconds":600}', 0, 0, ''),
('rul_01JFSEED000000000000000009', 'ram_low',          'RAM running out',          'metric_threshold', 'today', 0, 0, 'all',
  '{"metric":"mem_available","op":"lt","threshold":10,"clear":15,"recover_for_seconds":120}', 300, 0, '');
