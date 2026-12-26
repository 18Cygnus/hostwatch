package config

import (
	"context"

	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

type Restore struct {
	Now, BackupAt, ArchiveSize int64
	Trigger, SHA256            string
	KeepAPITokens              bool
	GraceSeconds               *int64
	Outside                    func(string) bool
}

type RestoredUser struct {
	Email, Role string
	Disabled    bool
}

type RestoredState struct {
	Users                                        []RestoredUser
	Hosts, Sessions, EnrollmentTokens, APITokens int
	Invites                                      int
	GraceSeconds                                 int64
	OldFolder, OldBucket                         string
}

func ApplyRestore(ctx context.Context, tx *sqlitex.Tx, r Restore) (s RestoredState, err error) {
	revoke := func(count *int, query string) {
		if err != nil {
			return
		}
		result, failed := tx.ExecContext(ctx, query, r.Now)
		if err = failed; err == nil {
			var n int64
			n, err = result.RowsAffected()
			*count = int(n)
		}
	}
	revoke(&s.Sessions, "UPDATE sessions SET revoked_at = ?, revoked_reason = 'restore' WHERE revoked_at IS NULL")
	revoke(&s.EnrollmentTokens, "UPDATE enrollment_tokens SET revoked_at = ? WHERE revoked_at IS NULL")
	revoke(&s.Invites, "UPDATE invites SET revoked_at = ? WHERE revoked_at IS NULL AND used_at IS NULL")
	if !r.KeepAPITokens {
		revoke(&s.APITokens, "UPDATE api_tokens SET revoked_at = ? WHERE revoked_at IS NULL")
	}
	if err != nil {
		return s, err
	}
	if err := ownBackupSucceeded(ctx, tx, r); err != nil {
		return s, err
	}
	if r.Outside != nil {
		if s.OldFolder, err = forgetFoldersOutside(ctx, tx, r.Outside); err != nil {
			return s, err
		}
		if s.OldBucket, err = switchS3Off(ctx, tx); err != nil {
			return s, err
		}
	}
	if err := tx.QueryRowContext(ctx, `UPDATE hub_settings SET restored_at = ?1, restored_backup_at = ?2, updated_at = ?1,
		restore_grace_seconds = coalesce(?3, restore_grace_seconds) RETURNING restore_grace_seconds`,
		r.Now, r.BackupAt, r.GraceSeconds).Scan(&s.GraceSeconds); err != nil {
		return s, err
	}
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM hosts").Scan(&s.Hosts); err != nil {
		return s, err
	}
	rows, err := tx.QueryContext(ctx, "SELECT email, role, disabled_at IS NOT NULL FROM users ORDER BY email")
	if err != nil {
		return s, err
	}
	defer rows.Close()
	for rows.Next() {
		var u RestoredUser
		if err := rows.Scan(&u.Email, &u.Role, &u.Disabled); err != nil {
			return s, err
		}
		s.Users = append(s.Users, u)
	}
	return s, rows.Err()
}

func ownBackupSucceeded(ctx context.Context, tx *sqlitex.Tx, r Restore) error {
	result, err := tx.ExecContext(ctx, `UPDATE backup_runs SET status = 'ok', sha256 = ?, size_bytes = ?, finished_at = started_at, error = NULL
		WHERE status = 'running' AND started_at = ? AND trigger = ?`, r.SHA256, r.ArchiveSize, r.BackupAt, r.Trigger)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n == 0 {
		return err
	}
	_, err = tx.ExecContext(ctx, "UPDATE backup_settings SET last_success_at = max(coalesce(last_success_at, 0), ?)", r.BackupAt)
	return err
}

func switchS3Off(ctx context.Context, tx *sqlitex.Tx) (old string, err error) {
	if err := tx.QueryRowContext(ctx, "SELECT iif(s3_enabled, s3_bucket || ' at ' || s3_endpoint, '') FROM backup_settings").Scan(&old); err != nil {
		return "", err
	}
	for _, statement := range []string{"UPDATE backup_settings SET s3_enabled = 0", "UPDATE backup_runs SET s3_key = NULL"} {
		if _, err := tx.ExecContext(ctx, statement); err != nil {
			return "", err
		}
	}
	return old, nil
}

func forgetFoldersOutside(ctx context.Context, tx *sqlitex.Tx, isOutside func(string) bool) (old string, err error) {
	if old, err = BackupLocalDir(tx); err != nil {
		return "", err
	}
	if old == "backups" || !isOutside(old) {
		old = ""
	} else if _, err := tx.ExecContext(ctx, "UPDATE backup_settings SET local_dir = 'backups'"); err != nil {
		return "", err
	}
	rows, err := tx.QueryContext(ctx, "SELECT id, local_path FROM backup_runs WHERE local_path IS NOT NULL")
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var outside []string
	for rows.Next() {
		var id, path string
		if err := rows.Scan(&id, &path); err != nil {
			return "", err
		}
		if isOutside(path) {
			outside = append(outside, id)
		}
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	for _, id := range outside {
		if err := ForgetBackupFile(ctx, tx, id); err != nil {
			return "", err
		}
	}
	return old, nil
}
