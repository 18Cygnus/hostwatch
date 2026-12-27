package api

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/18cygnus/hostwatch/internal/audit"
	"github.com/18cygnus/hostwatch/internal/backup"
	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/httpx"
	"github.com/18cygnus/hostwatch/internal/ids"
	"github.com/18cygnus/hostwatch/internal/secrets"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

const bucketWarning = "The bucket must be private: archives are not encrypted. They hold email addresses and names, password and token hashes, " +
	"host names and IP addresses, channel names and the audit log. Stored channel secrets, the S3 secret and the heartbeat URL stay encrypted, " +
	"and the master key is not in them."

type backupsAPI struct {
	inventory
	backups   *backup.Service
	key       secrets.Key
	guard     outbound
	tests     *httpx.Limiter
	downloads *httpx.Limiter
	configDir string
	lookup    func(string) (string, bool)
	publish   func(string, any)
}

func BackupHandlers(db *sqlitex.DB, backups *backup.Service, key secrets.Key, guard outbound, configDir string,
	lookup func(string) (string, bool), publish func(string, any), c clock.Clock, log *slog.Logger) map[string]http.Handler {
	v := backupsAPI{inventory{db: db, clock: c, log: log}, backups, key, guard,
		httpx.NewLimiter(c, testEvery, testBurst, limiterSize), httpx.NewLimiter(c, classes[chargedByHandler].interval, classes[chargedByHandler].burst, limiterSize),
		configDir, lookup, publish}
	return jsonHandlers(log, map[string]func(http.ResponseWriter, *http.Request) error{
		"listBackups":          v.list,
		"runBackupNow":         v.run,
		"getBackup":            v.get,
		"downloadBackup":       v.download,
		"verifyBackup":         v.verify,
		"getBackupSettings":    asJSON(v.settings),
		"updateBackupSettings": v.updateSettings,
		"testBackupTarget":     v.testTarget,
	})
}

type backupView struct {
	ID             string     `json:"id"`
	Trigger        string     `json:"trigger"`
	Status         string     `json:"status"`
	StartedAt      time.Time  `json:"started_at"`
	FinishedAt     *time.Time `json:"finished_at"`
	SizeBytes      *int64     `json:"size_bytes"`
	SHA256         *string    `json:"sha256"`
	AppVersion     string     `json:"app_version"`
	SchemaVersion  int        `json:"schema_version"`
	MasterKeyID    *string    `json:"master_key_id"`
	LocalDeletedAt *time.Time `json:"local_deleted_at"`
	S3Status       string     `json:"s3_status"`
	S3Key          *string    `json:"s3_key"`
	VerifiedAt     *time.Time `json:"verified_at"`
	RequestedBy    *userRef   `json:"requested_by"`
	Error          *string    `json:"error"`
	Downloadable   bool       `json:"downloadable"`
}

func moment(seconds *int64) *time.Time {
	if seconds == nil {
		return nil
	}
	return instant(*seconds)
}

func (v backupsAPI) view(r storeconfig.BackupRun) backupView {
	return viewBackup(r, v.backups.Local(r)[0])
}

func viewBackup(r storeconfig.BackupRun, local bool) backupView {
	out := backupView{ID: r.ID, Trigger: r.Trigger, Status: r.Status, StartedAt: utc(r.StartedAt), FinishedAt: moment(r.FinishedAt),
		SizeBytes: r.SizeBytes, SHA256: r.SHA256, AppVersion: r.AppVersion, SchemaVersion: r.SchemaVersion, MasterKeyID: r.MasterKeyID,
		LocalDeletedAt: moment(r.LocalDeletedAt), S3Status: r.S3Status, S3Key: r.S3Key, VerifiedAt: moment(r.VerifiedAt), Error: r.Error,
		Downloadable: local}
	if r.RequestedBy != nil && r.RequestedByName != nil {
		out.RequestedBy = &userRef{*r.RequestedBy, *r.RequestedByName}
	}
	return out
}

func (v backupsAPI) one(r *http.Request) (run storeconfig.BackupRun, err error) {
	err = v.read(r, func(tx *sqlitex.Tx) (err error) {
		run, err = storeconfig.BackupRunByID(r.Context(), tx, r.PathValue("backup_id"))
		return err
	})
	return run, err
}

func (v backupsAPI) list(w http.ResponseWriter, r *http.Request) error {
	limit, err := pageLimit(r)
	if err != nil {
		return err
	}
	var before int64
	var beforeID string
	if cursor := r.URL.Query().Get("cursor"); cursor != "" {
		raw, err := base64.RawURLEncoding.DecodeString(cursor)
		at, id, _ := strings.Cut(string(raw), ".")
		if err != nil || !ids.Valid(ids.Backup, id) {
			return errBody
		}
		if before, err = strconv.ParseInt(at, 10, 64); err != nil {
			return errBody
		}
		beforeID = id
	}
	var runs []storeconfig.BackupRun
	if err := v.read(r, func(tx *sqlitex.Tx) (err error) {
		runs, err = storeconfig.BackupRuns(r.Context(), tx, before, beforeID, limit+1)
		return err
	}); err != nil {
		return err
	}
	page := listPage[backupView]{Items: []backupView{}}
	if len(runs) > limit {
		runs = runs[:limit]
		last := runs[limit-1]
		next := base64.RawURLEncoding.EncodeToString([]byte(strconv.FormatInt(last.StartedAt, 10) + "." + last.ID))
		page.NextCursor = &next
	}
	for i, local := range v.backups.Local(runs...) {
		page.Items = append(page.Items, viewBackup(runs[i], local))
	}
	return respond(w, http.StatusOK, page)
}

func (v backupsAPI) get(w http.ResponseWriter, r *http.Request) error {
	run, err := v.one(r)
	if err != nil {
		return err
	}
	return respond(w, http.StatusOK, v.view(run))
}

func (v backupsAPI) run(w http.ResponseWriter, r *http.Request) error {
	p := principalOf(r)
	run, err := v.backups.Start(r.Context(), p.User.ID, func(tx *sqlitex.Tx, run storeconfig.BackupRun) error {
		return audited(tx, r, v.clock.Now(), "backup.run", "backup", run.ID, nil)
	})
	if errors.Is(err, backup.ErrBusy) {
		return refusal{Status: http.StatusConflict, Code: "backup_in_progress", Detail: "A backup is already running."}
	}
	if err != nil {
		return err
	}
	run.RequestedByName = &p.User.DisplayName
	return respond(w, http.StatusAccepted, v.view(run))
}

func unopened(w http.ResponseWriter, err error) error {
	switch {
	case errors.Is(err, backup.ErrNotLocal):
		return refusal{Status: http.StatusNotFound, Code: "backup_not_local", Detail: "There is no local archive of this backup."}
	case errors.Is(err, backup.ErrHung):
		w.Header().Set("Retry-After", "5")
		return refusal{Status: http.StatusServiceUnavailable, Code: "unavailable", Detail: "The backup folder does not answer. Is its disk or network share connected?"}
	}
	return err
}

func (v backupsAPI) download(w http.ResponseWriter, r *http.Request) error {
	run, err := v.one(r)
	if err != nil {
		return err
	}
	archive, err := v.backups.Open(run)
	if err != nil {
		return unopened(w, err)
	}
	defer archive.Close()
	quota := v.downloads.Take(principalOf(r).ID())
	quota.SetHeaders(w.Header())
	if !quota.OK {
		return refusal{Status: http.StatusTooManyRequests, Code: "rate_limited"}
	}
	sum := sha256.New()
	size, err := io.Copy(sum, archive)
	if err != nil {
		return err
	}
	if _, err := archive.Seek(0, io.SeekStart); err != nil {
		return err
	}
	if err := v.write(r.Context(), func(tx *sqlitex.Tx, now time.Time) error {
		return audited(tx, r, now, "backup.download", "backup", run.ID, nil)
	}); err != nil {
		return err
	}
	header := w.Header()
	header.Set("Content-Type", "application/gzip")
	header.Set("Content-Disposition", `attachment; filename="`+filepath.Base(*run.LocalPath)+`"`)
	header.Set("X-Content-SHA256", hex.EncodeToString(sum.Sum(nil)))
	header.Set("Content-Length", strconv.FormatInt(size, 10))
	if r.Method != http.MethodHead {
		io.CopyN(w, archive, size)
	}
	return nil
}

type verification struct {
	BackupID       string    `json:"backup_id"`
	OK             bool      `json:"ok"`
	IntegrityCheck *string   `json:"integrity_check"`
	MasterKeyID    *string   `json:"master_key_id"`
	SHAMatches     bool      `json:"sha256_matches_manifest"`
	VerifiedAt     time.Time `json:"verified_at"`
}

func (v backupsAPI) verify(w http.ResponseWriter, r *http.Request) error {
	run, err := v.one(r)
	if err != nil {
		return err
	}
	httpx.NoWriteDeadline(w)
	result, err := v.backups.Verify(r.Context(), run)
	if err != nil {
		return unopened(w, err)
	}
	if err := v.write(r.Context(), func(tx *sqlitex.Tx, now time.Time) error {
		outcome := "error"
		if result.OK {
			outcome = "ok"
		}
		p := principalOf(r)
		return audit.Write(tx, now, audit.Entry{ActorUserID: p.User.ID, ActorLabel: p.Label(), Action: "backup.verify",
			TargetType: "backup", TargetID: run.ID, Outcome: outcome, IP: clientOf(r).IP})
	}); err != nil {
		return err
	}
	return respond(w, http.StatusOK, verification{run.ID, result.OK, optional(result.Integrity), optional(result.MasterKeyID),
		result.SHAMatches, stamp(result.At)})
}

type settingsView struct {
	Enabled           bool       `json:"enabled"`
	ScheduleTime      string     `json:"schedule_time"`
	KeepCount         int        `json:"keep_count"`
	LocalDir          string     `json:"local_dir"`
	PreUpgradeEnabled bool       `json:"pre_upgrade_enabled"`
	StaleAfterHours   int        `json:"stale_after_hours"`
	S3Enabled         bool       `json:"s3_enabled"`
	S3Endpoint        *string    `json:"s3_endpoint"`
	S3Bucket          *string    `json:"s3_bucket"`
	S3Region          *string    `json:"s3_region"`
	S3Prefix          string     `json:"s3_prefix"`
	S3PathStyle       bool       `json:"s3_path_style"`
	S3AccessKey       *string    `json:"s3_access_key"`
	S3SecretSet       bool       `json:"s3_secret_set"`
	S3NeedsReentry    bool       `json:"s3_needs_reentry"`
	Timezone          string     `json:"timezone"`
	LastSuccessAt     *time.Time `json:"last_success_at"`
	LastError         *string    `json:"last_error"`
	LastErrorAt       *time.Time `json:"last_error_at"`
	LocalFreeBytes    *int64     `json:"local_free_bytes"`
	BucketWarning     string     `json:"bucket_warning"`
}

func viewSettings(s storeconfig.BackupSettings) settingsView {
	return settingsView{s.Enabled, s.ScheduleTime, s.KeepCount, s.LocalDir, s.PreUpgrade, s.StaleAfterHours, s.S3Enabled, s.S3Endpoint,
		s.S3Bucket, s.S3Region, s.S3Prefix, s.S3PathStyle, s.S3AccessKey, s.S3SecretSet, s.S3NeedsReentry, s.Timezone,
		moment(s.LastSuccessAt), s.LastError, moment(s.LastErrorAt), nil, bucketWarning}
}

func (v backupsAPI) viewWithSpace(s storeconfig.BackupSettings) settingsView {
	out := viewSettings(s)
	out.LocalFreeBytes = v.backups.Free(s.LocalDir)
	return out
}

func (v backupsAPI) settings(r *http.Request) (any, error) {
	var s storeconfig.BackupSettings
	if err := v.read(r, func(tx *sqlitex.Tx) (err error) {
		s, err = storeconfig.ReadBackupSettings(r.Context(), tx)
		return err
	}); err != nil {
		return nil, err
	}
	return v.viewWithSpace(s), nil
}

func (v backupsAPI) updateSettings(w http.ResponseWriter, r *http.Request) error {
	var body map[string]jsontext.Value
	if err := decode(r, &body); err != nil || body == nil {
		return errBody
	}
	values, err := checked(body)
	if err != nil {
		return err
	}
	if err := v.refusedEndpoint(r.Context(), values); err != nil {
		return err
	}
	var before storeconfig.BackupSettings
	if err := v.read(r, func(tx *sqlitex.Tx) (err error) {
		before, err = storeconfig.ReadBackupSettings(r.Context(), tx)
		return err
	}); err != nil {
		return err
	}
	stored, err := json.Marshal(viewSettings(before))
	if err != nil {
		return err
	}
	var old map[string]any
	if err := json.Unmarshal(stored, &old); err != nil {
		return err
	}
	columns := map[string]any{}
	for field, value := range values {
		if field != "s3_secret_key" && !unchanged(value, old[field]) {
			columns[field] = value
		}
	}
	var bad invalid
	if dir, ok := columns["local_dir"].(string); ok {
		if err := v.db.Hostwatch.Writer.Check(r.Context()); err != nil {
			return err
		}
		problem := v.backups.CheckFolder(r.Context(), dir, v.configDir, v.lookup)
		bad.require(problem == "", "local_dir", "invalid_format", problem)
	}
	if err := bad.err(); err != nil {
		return err
	}
	secret, secretSent := values["s3_secret_key"].(*string)
	after, fields, redirected := before, slices.Collect(maps.Keys(columns)), false
	if len(columns) > 0 || secretSent {
		ctx := r.Context()
		if err := v.write(ctx, func(tx *sqlitex.Tx, now time.Time) (err error) {
			current, err := storeconfig.ReadBackupSettings(ctx, tx)
			if err != nil {
				return err
			}
			changes := maps.Clone(columns)
			if secret != nil || secretSent && current.S3SecretSet {
				changes["s3_secret_key"], fields = secret, append(fields, "s3_secret_key")
			}
			if after = current; len(changes) == 0 {
				return nil
			}
			if redirected = slices.ContainsFunc(fields, func(field string) bool { return strings.HasPrefix(field, "s3_") }); redirected {
				if err := merged(current, changes).check(current, secretSent); err != nil {
					return err
				}
			}
			if slices.ContainsFunc(fields, func(field string) bool { return field == "s3_endpoint" || field == "s3_bucket" || field == "s3_prefix" }) {
				if err := storeconfig.S3Moved(ctx, tx); err != nil {
					return err
				}
			}
			if redirected {
				if err := storeconfig.S3Quiet(ctx, tx); err != nil {
					return err
				}
			}
			if _, ok := changes["s3_secret_key"]; ok {
				delete(changes, "s3_secret_key")
				changes["s3_secret_enc"], changes["s3_key_id"], changes["s3_needs_reentry"] = nil, nil, false
				if secret != nil {
					changes["s3_secret_enc"], changes["s3_key_id"] = v.key.Seal(secrets.S3Secret(), []byte(*secret)), v.key.ID()
				}
			}
			if err := storeconfig.UpdateBackupSettings(ctx, tx, changes, now); err != nil {
				return err
			}
			if _, _, err := storeconfig.ScanSecrets(tx, v.key.ID()); err != nil {
				return err
			}
			if after, err = storeconfig.ReadBackupSettings(ctx, tx); err != nil {
				return err
			}
			slices.Sort(fields)
			return audited(tx, r, now, "backup.settings_update", "backup_settings", "", map[string]any{"fields": fields})
		}); err != nil {
			return err
		}
		if redirected {
			v.backups.Redirect()
		}
		v.publish("hub.status_changed", struct{}{})
	}
	return respond(w, http.StatusOK, v.viewWithSpace(after))
}
