CREATE TABLE hub_events_0004 (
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
INSERT INTO hub_events_0004 SELECT * FROM hub_events;
DROP TABLE hub_events;
ALTER TABLE hub_events_0004 RENAME TO hub_events;
CREATE INDEX idx_hub_events_ts   ON hub_events(ts DESC);
CREATE INDEX idx_hub_events_host ON hub_events(host_id, ts DESC) WHERE host_id IS NOT NULL;
