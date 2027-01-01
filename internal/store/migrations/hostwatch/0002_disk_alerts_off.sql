CREATE TABLE disk_alerts_off (
  host_id TEXT NOT NULL REFERENCES hosts(id) ON DELETE CASCADE,
  mount   TEXT NOT NULL CHECK (length(mount) > 0),
  off_by  TEXT REFERENCES users(id) ON DELETE SET NULL,
  off_at  INTEGER NOT NULL,
  PRIMARY KEY (host_id, mount)
) STRICT, WITHOUT ROWID;
