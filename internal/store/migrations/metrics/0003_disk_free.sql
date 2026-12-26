ALTER TABLE host_disks_1m DROP COLUMN used_pct;
ALTER TABLE host_disks_1m ADD COLUMN free_bytes INTEGER;
ALTER TABLE host_disks_1m ADD COLUMN used_pct REAL GENERATED ALWAYS AS
  (coalesce(100.0 * used_bytes / nullif(used_bytes + coalesce(free_bytes, total_bytes - used_bytes), 0), 0)) VIRTUAL;
