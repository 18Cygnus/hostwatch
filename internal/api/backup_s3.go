package api

import (
	"cmp"
	"context"
	"encoding/json/jsontext"
	"errors"
	"maps"
	"net"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/18cygnus/hostwatch/internal/audit"
	"github.com/18cygnus/hostwatch/internal/backup"
	"github.com/18cygnus/hostwatch/internal/backup/s3"
	"github.com/18cygnus/hostwatch/internal/httpx"
	"github.com/18cygnus/hostwatch/internal/netguard"
	"github.com/18cygnus/hostwatch/internal/secrets"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

var (
	bucketName = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)
	regionName = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)
	accessKey  = regexp.MustCompile(`^[!-+\-.0-~]{1,128}$`)
	secretKey  = regexp.MustCompile(`^[ -~]{1,256}$`)
)

func matching(pattern *regexp.Regexp, message string) rule {
	return typed(`"n`, func(s *string) (any, *rejection) {
		if s != nil && !pattern.MatchString(*s) {
			return nil, &rejection{code: "invalid_format", message: message}
		}
		return s, nil
	})
}

var backupRules = map[string]rule{
	"enabled":             flag,
	"schedule_time":       timeOfDay,
	"keep_count":          number(1, 90),
	"pre_upgrade_enabled": flag,
	"stale_after_hours":   number(2, 720),
	"local_dir": typed(`"`, func(dir string) (any, *rejection) {
		if dir == "" {
			return nil, &rejection{code: "invalid_format", message: "Must name a folder."}
		}
		return dir, nil
	}),
	"s3_enabled":    flag,
	"s3_path_style": flag,
	"s3_prefix": typed(`"`, func(prefix string) (any, *rejection) {
		parts := strings.Split(strings.Trim(prefix, "/"), "/")
		if len(prefix) > 200 || strings.ContainsFunc(prefix, unicode.IsControl) || slices.Contains(parts, ".") || slices.Contains(parts, "..") {
			return nil, &rejection{code: "invalid_format", message: "Must be a folder name of at most 200 bytes, without . or .. in it."}
		}
		return prefix, nil
	}),
	"s3_endpoint": typed(`"n`, func(endpoint *string) (any, *rejection) {
		if endpoint == nil {
			return endpoint, nil
		}
		_, err := s3.ParseEndpoint(*endpoint)
		if errors.Is(err, netguard.ErrCredentials) {
			return nil, &rejection{"target_has_credentials", "invalid_format", "Must not carry a user name or password."}
		}
		if err != nil {
			return nil, &rejection{code: "invalid_format", message: "Must be http:// or https:// and a host, with a port if it needs one, and nothing else."}
		}
		return endpoint, nil
	}),
	"s3_bucket":     matching(bucketName, "Must be 3 to 63 characters: a-z, 0-9, dots and hyphens."),
	"s3_region":     matching(regionName, "Must be the name of a region, such as us-east-1."),
	"s3_access_key": matching(accessKey, "Must be the access key id, without spaces."),
	"s3_secret_key": matching(secretKey, "Must be the secret access key, at most 256 characters."),
}

func unusableTarget(code string, fields invalid) error {
	return refusal{Status: http.StatusUnprocessableEntity, Code: code, Errors: fields}
}

type s3Fields struct {
	endpoint, bucket, accessKey *string
	enabled, pathStyle, secret  bool
}

func merged(s storeconfig.BackupSettings, changes map[string]any) s3Fields {
	f := s3Fields{s.S3Endpoint, s.S3Bucket, s.S3AccessKey, s.S3Enabled, s.S3PathStyle, s.S3SecretSet}
	for field, into := range map[string]**string{"s3_endpoint": &f.endpoint, "s3_bucket": &f.bucket, "s3_access_key": &f.accessKey} {
		if value, ok := changes[field].(*string); ok {
			*into = value
		}
	}
	for field, into := range map[string]*bool{"s3_enabled": &f.enabled, "s3_path_style": &f.pathStyle} {
		if value, ok := changes[field].(bool); ok {
			*into = value
		}
	}
	if value, ok := changes["s3_secret_key"].(*string); ok {
		f.secret = value != nil
	}
	return f
}

func same(a, b *string) bool { return a == b || a != nil && b != nil && *a == *b }

func (f s3Fields) check(before storeconfig.BackupSettings, secretSent bool) error {
	if before.S3SecretSet && !secretSent && (!same(f.endpoint, before.S3Endpoint) || !same(f.bucket, before.S3Bucket)) {
		return unusableTarget("secret_required", invalid{{Field: "s3_secret_key", Code: "required",
			Message: "Send it again: the endpoint or the bucket changed."}})
	}
	if !f.enabled {
		return nil
	}
	var bad invalid
	for field, set := range map[string]bool{"s3_endpoint": f.endpoint != nil, "s3_bucket": f.bucket != nil,
		"s3_access_key": f.accessKey != nil, "s3_secret_key": f.secret} {
		bad.require(set, field, "required", "Needed to copy backups to S3.")
	}
	if f.endpoint != nil && !f.pathStyle {
		u, err := s3.ParseEndpoint(*f.endpoint)
		bad.require(err == nil && net.ParseIP(u.Hostname()) == nil, "s3_path_style", "invalid_format",
			"Switch path style on: an endpoint that is an IP address cannot carry the bucket in its name.")
	}
	slices.SortFunc(bad, func(a, b httpx.FieldError) int { return strings.Compare(a.Field, b.Field) })
	return bad.err()
}

func (v backupsAPI) refusedEndpoint(ctx context.Context, values map[string]any) error {
	endpoint, ok := values["s3_endpoint"].(*string)
	if !ok || endpoint == nil {
		return nil
	}
	if no := targetRefusal(ctx, v.guard, *endpoint); no != nil {
		return unusableTarget(no.problem, invalid{{Field: "s3_endpoint", Code: no.code, Message: no.message}})
	}
	return nil
}

type probeStep struct {
	Name  string  `json:"name"`
	OK    bool    `json:"ok"`
	Error *string `json:"error"`
}

type probeResult struct {
	Target    string      `json:"target"`
	OK        bool        `json:"ok"`
	LatencyMS int64       `json:"latency_ms"`
	Steps     []probeStep `json:"steps"`
	Error     *string     `json:"error"`
	TestedAt  time.Time   `json:"tested_at"`
}

func (v backupsAPI) draft(ctx context.Context, sent map[string]jsontext.Value) (target backup.Target, err error) {
	values, err := checked(sent)
	if err != nil {
		return target, err
	}
	var settings storeconfig.BackupSettings
	var stored storeconfig.S3Target
	if err := v.db.Hostwatch.Reader.Do(ctx, func(tx *sqlitex.Tx) (err error) {
		if settings, err = storeconfig.ReadBackupSettings(ctx, tx); err != nil {
			return err
		}
		stored, err = storeconfig.ReadS3Target(ctx, tx)
		return err
	}); err != nil {
		return target, err
	}
	fields := merged(settings, values)
	fields.enabled = true
	secret, given := values["s3_secret_key"].(*string)
	if err := fields.check(settings, given); err != nil {
		return target, err
	}
	if err := v.refusedEndpoint(ctx, map[string]any{"s3_endpoint": fields.endpoint}); err != nil {
		return target, err
	}
	region, prefix := stored.Region, stored.Prefix
	if value, ok := values["s3_region"].(*string); ok {
		region = ""
		if value != nil {
			region = *value
		}
	}
	if value, ok := values["s3_prefix"].(string); ok {
		prefix = value
	}
	target.Endpoint, target.Name, target.AccessKey = *fields.endpoint, *fields.bucket, *fields.accessKey
	target.Region, target.Prefix, target.PathStyle = region, prefix, fields.pathStyle
	if given {
		target.SecretKey = *secret
		return target, nil
	}
	plain, err := v.key.Open(secrets.S3Secret(), stored.Secret)
	if err != nil || stored.NeedsReentry {
		return target, refuse(http.StatusConflict, "secret_needs_reentry")
	}
	target.SecretKey = string(plain)
	return target, nil
}

func (v backupsAPI) testTarget(w http.ResponseWriter, r *http.Request) error {
	var body struct {
		Target string                    `json:"target"`
		S3     map[string]jsontext.Value `json:"s3"`
	}
	if err := decode(r, &body); err != nil {
		return err
	}
	if body.Target != "local" && body.Target != "s3" {
		return invalid{{Field: "target", Code: "invalid_format", Message: `Must be "local" or "s3".`}}
	}
	ctx := r.Context()
	var target backup.Target
	if body.Target == "s3" {
		var err error
		if target, err = v.draft(ctx, body.S3); err != nil {
			return err
		}
	}
	if err := v.db.Hostwatch.Writer.Check(ctx); err != nil {
		return err
	}
	if quota := v.tests.Take(body.Target); !quota.OK {
		quota.SetHeaders(w.Header())
		return refusal{Status: http.StatusTooManyRequests, Code: "rate_limited",
			Detail: "This target was just tested several times. Wait before the next test."}
	}
	detached := v.db.Hostwatch.Writer.Unguarded(context.WithoutCancel(ctx))
	started := v.clock.Now()
	var steps []backup.Step
	if body.Target == "s3" {
		steps = v.backups.ProbeRemote(detached, target)
	} else {
		var err error
		if steps, err = v.backups.ProbeFolder(detached); err != nil {
			return err
		}
	}
	finished := v.clock.Now()
	result := probeResult{Target: body.Target, OK: true, LatencyMS: finished.Sub(started).Milliseconds(), Steps: []probeStep{},
		TestedAt: stamp(finished)}
	for _, step := range steps {
		result.Steps = append(result.Steps, probeStep{step.Name, step.Code == "", optional(step.Code)})
		if step.Code != "" && result.OK {
			result.OK, result.Error = false, optional(step.Code)
		}
	}
	if err := v.write(detached, func(tx *sqlitex.Tx, now time.Time) error {
		outcome := "ok"
		if !result.OK {
			outcome = "error"
		}
		p, meta := principalOf(r), map[string]any{}
		if len(body.S3) > 0 {
			meta["draft"] = true
		}
		return audit.Write(tx, now, audit.Entry{ActorUserID: p.User.ID, ActorLabel: p.Label(), Action: "backup.test_target",
			TargetType: "backup_target", TargetID: body.Target, Outcome: outcome, IP: clientOf(r).IP, Meta: meta})
	}); err != nil {
		return err
	}
	v.publish("hub.status_changed", struct{}{})
	return respond(w, http.StatusOK, result)
}

func checked(body map[string]jsontext.Value) (map[string]any, error) {
	values := map[string]any{}
	var bad invalid
	problem := "validation_failed"
	for _, field := range slices.Sorted(maps.Keys(body)) {
		check, known := backupRules[field]
		if !known {
			return nil, errBody
		}
		value, no := check(body[field])
		if no == wrongType {
			return nil, errBody
		}
		if no != nil {
			bad.require(false, field, no.code, no.message)
			problem = cmp.Or(no.problem, problem)
		}
		values[field] = value
	}
	if len(bad) > 0 {
		return nil, unusableTarget(problem, bad)
	}
	return values, nil
}
