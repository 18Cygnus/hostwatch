package backup

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/netip"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/18cygnus/hostwatch/internal/backup/s3"
	"github.com/18cygnus/hostwatch/internal/clock"
	"github.com/18cygnus/hostwatch/internal/secrets"
	storeconfig "github.com/18cygnus/hostwatch/internal/store/config"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

const (
	firstRetry  = time.Minute
	lastRetry   = time.Hour
	needsSecret = "secret_needs_reentry"
)

var probeBudget = 20 * time.Second

type Outbound interface {
	s3.Client
	Resolve(context.Context, string) ([]netip.Addr, error)
	Dial(context.Context, string) (net.Conn, error)
}

type Target struct {
	s3.Bucket
	Prefix string
}

func Download(from s3.Bucket, key string) func(context.Context, io.Writer) error {
	return func(ctx context.Context, to io.Writer) error {
		return from.Get(ctx, key, to, maxDatabase+maxDatabase/100+maxManifest+maxPadding)
	}
}

func (t Target) key(name string) string {
	if folder := strings.Trim(t.Prefix, "/"); folder != "" {
		return folder + "/" + name
	}
	return name
}

func (s *Service) Retry() {
	select {
	case s.again <- struct{}{}:
	default:
	}
}

func (s *Service) Redirect() {
	if stop := s.sending.Load(); stop != nil {
		(*stop)()
	}
	s.Retry()
}

func (s *Service) upload(ctx context.Context, timers clock.Timers) {
	var notBefore time.Duration
	wait := firstRetry
	var next <-chan time.Time
	for {
		if next == nil {
			next = timers.After(tick)
		}
		select {
		case <-ctx.Done():
			return
		case <-s.again:
			notBefore, wait = 0, firstRetry
		case <-next:
			next = nil
		}
		if timers.Elapsed() < notBefore {
			continue
		}
		asked, err := s.ship(ctx)
		if ctx.Err() != nil {
			return
		}
		if err == nil {
			wait = firstRetry
			continue
		}
		pause := max(asked, wait)
		s.log.Error("the backup was not copied to S3", "reason", s3.Code(err), "error", err, "next_try_in", pause)
		notBefore, wait = timers.Elapsed()+pause, min(2*wait, lastRetry)
	}
}

func (s *Service) ship(ctx context.Context) (asked time.Duration, err error) {
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	s.sending.Store(&stop)
	var stored storeconfig.S3Target
	var run storeconfig.BackupRun
	if err := s.db.Reader.Do(ctx, func(tx *sqlitex.Tx) (err error) {
		if stored, err = storeconfig.ReadS3Target(ctx, tx); err != nil || !stored.Enabled {
			return err
		}
		if run, err = storeconfig.NewestBackup(ctx, tx); errors.Is(err, storeconfig.ErrNotFound) {
			return nil
		}
		return err
	}); ctx.Err() != nil {
		return 0, nil
	} else if err != nil || run.ID == "" || run.S3Status == "ok" {
		return 0, err
	}
	err = s.send(ctx, run, stored)
	if ctx.Err() != nil || errors.Is(err, ErrNotLocal) {
		return 0, nil
	}
	defer s.Changed()
	if err == nil {
		return 0, nil
	}
	var disk *fs.PathError
	if errors.As(err, &disk) {
		err = errors.Join(&s3.Error{Code: "archive_unreadable"}, err)
	}
	var refused *s3.Error
	if errors.As(err, &refused) {
		asked = refused.RetryAfter
	}
	return asked, errors.Join(err, s.db.Writer.Do(ctx, func(tx *sqlitex.Tx) error {
		return storeconfig.S3Failed(ctx, tx, run.ID, stored, "s3_"+s3.Code(err), s.clock.Now().Unix())
	}))
}

func (s *Service) target(stored storeconfig.S3Target) (Target, error) {
	secret, err := s.Key.Open(secrets.S3Secret(), stored.Secret)
	if err != nil || stored.NeedsReentry {
		return Target{}, &s3.Error{Code: needsSecret}
	}
	return Target{s3.Bucket{Endpoint: stored.Endpoint, Name: stored.Bucket, Region: stored.Region, AccessKey: stored.AccessKey,
		SecretKey: string(secret), PathStyle: stored.PathStyle, Client: s.Outbound, Clock: s.clock}, stored.Prefix}, nil
}

func (s *Service) send(ctx context.Context, run storeconfig.BackupRun, stored storeconfig.S3Target) error {
	target, err := s.target(stored)
	if err != nil {
		return err
	}
	archive, err := s.Open(run)
	if errors.Is(err, ErrHung) {
		return &s3.Error{Code: missing}
	}
	if err != nil {
		return err
	}
	defer archive.Close()
	info, err := archive.Stat()
	if err != nil {
		return err
	}
	damaged := func() error {
		if err := s.db.Writer.Do(ctx, func(tx *sqlitex.Tx) error {
			return storeconfig.RecordVerification(ctx, tx, run.ID, false, s.clock.Now().Unix())
		}); err != nil {
			return err
		}
		return &s3.Error{Code: "archive_damaged"}
	}
	if info.Size() != *run.SizeBytes {
		return damaged()
	}
	key := target.key(filepath.Base(archive.Name()))
	if err := s.db.Writer.Do(ctx, func(tx *sqlitex.Tx) error { return storeconfig.S3Sending(ctx, tx, run.ID, key) }); err != nil {
		return err
	}
	listed, err := target.List(ctx, target.key("backup-"))
	if err != nil {
		return err
	}
	if listed[key] != info.Size() {
		_, sum, _, err := read(ctx, archive, io.Discard)
		var disk *fs.PathError
		switch {
		case ctx.Err() != nil || errors.As(err, &disk):
			return cmp.Or(ctx.Err(), err)
		case err != nil || sum != *run.SHA256:
			return damaged()
		}
		if _, err := archive.Seek(0, io.SeekStart); err != nil {
			return err
		}
		if err := target.Put(ctx, key, rewindable(ctx, archive)); err != nil {
			return err
		}
		if listed, err = target.List(ctx, target.key("backup-")); err != nil {
			return err
		}
	}
	if listed[key] != info.Size() {
		return &s3.Error{Code: "not_stored"}
	}
	current := false
	if err := s.db.Writer.Do(ctx, func(tx *sqlitex.Tx) (err error) {
		current, err = storeconfig.S3Sent(ctx, tx, run.ID, stored)
		return err
	}); err != nil || !current {
		return err
	}
	s.log.Info("backup copied to S3", "backup_id", run.ID, "key", key)
	if err := s.pruneRemote(ctx, target, listed, run.Trigger); err != nil {
		s.log.Error("old backups were not removed from S3", "reason", s3.Code(err), "error", err)
		return s.db.Writer.Do(ctx, func(tx *sqlitex.Tx) error {
			return storeconfig.BackupError(ctx, tx, "s3_retention_"+s3.Code(err), s.clock.Now().Unix())
		})
	}
	return nil
}

func rewindable(ctx context.Context, archive io.ReadSeeker) io.ReadSeeker {
	return struct {
		io.Reader
		io.Seeker
	}{interruptible{ctx, archive}, archive}
}

func (s *Service) pruneRemote(ctx context.Context, target Target, listed map[string]int64, trigger string) error {
	plan, err := s.plan(ctx)
	if err != nil {
		return err
	}
	var rows []storeconfig.KeptBackup
	if err := s.db.Reader.Do(ctx, func(tx *sqlitex.Tx) (err error) {
		rows, err = storeconfig.RemoteBackups(ctx, tx)
		return err
	}); err != nil {
		return err
	}
	keep := plan.KeepCount
	if trigger == "pre_upgrade" {
		keep = 0
	}
	keys := map[string]string{}
	doomed := outdated(rows, keep, func(row storeconfig.KeptBackup) bool {
		keys[row.ID] = row.Path
		size, there := listed[row.Path]
		name := archiveName.FindStringSubmatch(path.Base(row.Path))
		return there && size == row.Size && name != nil && name[1] == tag(plan.InstanceID) && row.Path == target.key(name[0])
	})
	for _, id := range doomed {
		if err := target.Delete(ctx, keys[id]); err != nil {
			return err
		}
		if err := s.db.Writer.Do(ctx, func(tx *sqlitex.Tx) error { return storeconfig.ForgetRemoteBackup(ctx, tx, id) }); err != nil {
			return err
		}
	}
	return nil
}

type Step struct {
	Name, Code string
}

func (s *Service) ProbeRemote(ctx context.Context, target Target) (steps []Step) {
	ctx, cancel := context.WithTimeout(ctx, probeBudget)
	defer cancel()
	step := func(name string, err error) bool {
		code := ""
		if err != nil {
			code = s3.Code(err)
		}
		steps = append(steps, Step{name, code})
		return err == nil
	}
	target.Client, target.Clock = s.Outbound, s.clock
	endpoint, err := s3.ParseEndpoint(target.Endpoint)
	if err != nil {
		step("resolve", err)
		return steps
	}
	host, port := endpoint.Hostname(), endpoint.Port()
	if !target.PathStyle {
		host = target.Name + "." + host
	}
	if port == "" {
		port = map[string]string{"http": "80", "https": "443"}[endpoint.Scheme]
	}
	_, err = s.Outbound.Resolve(ctx, host)
	if !step("resolve", err) {
		return steps
	}
	conn, err := s.Outbound.Dial(ctx, net.JoinHostPort(host, port))
	if !step("connect", err) {
		return steps
	}
	conn.Close()
	random := make([]byte, 8)
	rand.Read(random)
	key, sent := target.key("hostwatch-probe-"+hex.EncodeToString(random)), []byte("hostwatch probe\n")
	tidy := func() error {
		ctx, done := context.WithTimeout(context.WithoutCancel(ctx), probeBudget/2)
		defer done()
		return target.Delete(ctx, key)
	}
	if !step("write", target.Put(ctx, key, bytes.NewReader(sent))) {
		tidy()
		return steps
	}
	var got bytes.Buffer
	err = target.Get(ctx, key, &got, int64(len(sent)))
	if err == nil && !bytes.Equal(got.Bytes(), sent) {
		err = &s3.Error{Code: "not_stored"}
	}
	if err == nil {
		var listed map[string]int64
		if listed, err = target.List(ctx, key); err == nil && listed[key] != int64(len(sent)) {
			err = &s3.Error{Code: "not_stored"}
		}
	}
	step("read", err)
	step("delete", tidy())
	return steps
}

func (s *Service) ProbeFolder(ctx context.Context) ([]Step, error) {
	plan, err := s.plan(ctx)
	if err != nil {
		return nil, err
	}
	dir := s.resolve(plan.LocalDir)
	steps, answering := answered(s, dir, func() (steps []Step) {
		step := func(name string, err error) bool {
			code := ""
			if err != nil {
				code = reason(err)
			}
			steps = append(steps, Step{name, code})
			return err == nil
		}
		var probe *os.File
		err := s.claim(ctx, dir)
		if err == nil {
			probe, err = os.CreateTemp(dir, marker+"-probe-*")
		}
		if err == nil {
			_, err = probe.WriteString("hostwatch probe\n")
			err = errors.Join(err, syncFile(probe), probe.Close())
		}
		if step("write", err) {
			got, err := os.ReadFile(probe.Name())
			if err == nil && string(got) != "hostwatch probe\n" {
				err = fmt.Errorf("the folder gave back %d other bytes", len(got))
			}
			step("read", err)
		}
		if probe != nil {
			step("delete", os.Remove(probe.Name()))
		}
		return steps
	})
	if !answering {
		return []Step{{"write", missing}}, nil
	}
	return steps, nil
}
