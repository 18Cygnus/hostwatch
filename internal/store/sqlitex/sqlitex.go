package sqlitex

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"syscall"

	"modernc.org/sqlite"

	"github.com/18cygnus/hostwatch/internal/store/migrations"
)

type Tx = sql.Tx

const (
	hostwatchAppID = 0x48574442
	metricsAppID   = 0x48574D54
)

const (
	sqliteError        = 1
	sqliteIOErr        = 10
	sqliteCorrupt      = 11
	sqliteFull         = 13
	sqliteNotADB       = 26
	sqliteIOErrShmSize = 4874
)

var errClosed = errors.New("sqlitex: database is closed")

type Options struct {
	Dir          string
	Readers      int
	ResetMetrics bool
	PreUpgrade   func(context.Context, File) error
	PreMetrics   func(context.Context, File) error
	Migrations   fs.FS
}

type DB struct {
	Hostwatch File
	Metrics   File
	lock      *os.File
}

type File struct {
	Writer *Writer
	Reader *Reader
}

func Open(ctx context.Context, o Options) (*DB, error) {
	if o.Migrations == nil {
		o.Migrations = migrations.FS
	}
	return open(ctx, o, o.Migrations)
}

var (
	ErrIntegrity = errors.New("sqlitex: the database is damaged")
	ErrNewer     = errors.New("database was written by a newer hostwatch; install the latest version or restore a backup")
)

func Inspect(ctx context.Context, path string) (version int, err error) {
	db, err := openPool(path, "?mode=ro&immutable=1", 1, func(context.Context, driver.Conn) error { return nil })
	if err != nil {
		return 0, err
	}
	defer db.Close()
	defer func() {
		if damage := corrupted(err); damage != nil {
			err = damage
		}
		err = withCause(ctx, err)
	}()
	var owner int
	var result string
	if err := db.QueryRowContext(ctx, "PRAGMA application_id").Scan(&owner); err != nil {
		return 0, err
	}
	if owner != hostwatchAppID {
		return 0, fmt.Errorf("%w: it is not a hostwatch.db, application_id is %d", ErrIntegrity, owner)
	}
	if err := db.QueryRowContext(ctx, "PRAGMA integrity_check(1)").Scan(&result); err != nil {
		return 0, err
	}
	if result != "ok" {
		return 0, fmt.Errorf("%w: %s", ErrIntegrity, result)
	}
	return version, db.QueryRowContext(ctx, "SELECT max(version) FROM schema_migrations").Scan(&version)
}

func open(ctx context.Context, o Options, fsys fs.FS) (_ *DB, err error) {
	dir, err := filepath.Abs(o.Dir)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	db := &DB{}
	if db.lock, err = LockDir(dir); err != nil {
		return nil, err
	}
	if err := os.RemoveAll(filepath.Join(dir, Staging)); err != nil {
		slog.Warn("what an interrupted restore left was not removed", "error", err)
	}
	defer func() {
		if err != nil {
			db.Close()
			err = withCause(ctx, err)
		}
	}()
	hostwatch, err := loadSchema(fsys, "hostwatch", hostwatchAppID)
	if err != nil {
		return nil, err
	}
	metrics, err := loadSchema(fsys, "metrics", metricsAppID)
	if err != nil {
		return nil, err
	}
	metrics.pragmas = append(metrics.pragmas, logLimits...)
	hostwatchPath, metricsPath := filepath.Join(dir, "hostwatch.db"), filepath.Join(dir, "metrics.db")
	preUpgrade := o.PreUpgrade
	if preUpgrade == nil {
		preUpgrade = func(context.Context, File) error {
			return errors.New("no backup hook for the pending upgrade; start the hub first")
		}
	}
	backedUp := false
	if db.Hostwatch.Writer, err = openWriter(ctx, hostwatchPath, hostwatch, func(ctx context.Context, f File) error {
		backedUp = true
		return preUpgrade(ctx, f)
	}); err != nil {
		return nil, fmt.Errorf("hostwatch.db: %w", err)
	}
	db.Hostwatch.Writer.lock = db.lock
	if !backedUp && o.PreMetrics != nil && behind(ctx, metricsPath, metrics) {
		if err := backUpConfigured(ctx, db.Hostwatch.Writer, hostwatchPath, hostwatch, o.PreMetrics); err != nil {
			slog.Warn("the backup before the upgrade failed, metrics.db is upgraded without it", "error", err)
		}
	}
	db.Metrics.Writer, err = openWriter(ctx, metricsPath, metrics, nil)
	if err != nil && o.ResetMetrics && ctx.Err() == nil {
		if moveErr := moveAside(metricsPath); moveErr != nil {
			err = errors.Join(err, moveErr)
		} else {
			slog.Warn("moved metrics.db to metrics.db.old", "error", err)
			db.Metrics.Writer, err = openWriter(ctx, metricsPath, metrics, nil)
		}
	}
	if errors.Is(err, ErrNewer) {
		return nil, fmt.Errorf("metrics.db: %w, or start once with --reset-metrics, which moves metrics.db aside and starts the graphs again", err)
	}
	if err != nil {
		return nil, fmt.Errorf("metrics.db: %w", err)
	}
	readers := max(o.Readers, 1)
	if db.Hostwatch.Reader, err = openReader(ctx, hostwatchPath, hostwatch, readers, metricsPath); err != nil {
		return nil, fmt.Errorf("hostwatch.db: %w", err)
	}
	if db.Metrics.Reader, err = openReader(ctx, metricsPath, metrics, readers, ""); err != nil {
		return nil, fmt.Errorf("metrics.db: %w", err)
	}
	if err = db.Metrics.Writer.checkpointBeside(metricsPath); err != nil {
		return nil, fmt.Errorf("metrics.db: %w", err)
	}
	return db, nil
}

func backUpConfigured(ctx context.Context, w *Writer, path string, s schema, backUp func(context.Context, File) error) error {
	if set, err := configured(ctx, w.db); err != nil || !set {
		return err
	}
	r, err := openReader(ctx, path, s, 1, "")
	if err != nil {
		return err
	}
	defer r.db.Close()
	return backUp(ctx, File{w, r})
}

func (db *DB) Close() error {
	var errs []error
	for _, r := range []*Reader{db.Hostwatch.Reader, db.Metrics.Reader} {
		if r != nil {
			errs = append(errs, r.db.Close())
		}
	}
	for _, w := range []*Writer{db.Hostwatch.Writer, db.Metrics.Writer} {
		if w != nil {
			errs = append(errs, w.close())
		}
	}
	return errors.Join(append(errs, db.lock.Close())...)
}

func LockDir(dir string) (*os.File, error) {
	f, err := os.OpenFile(filepath.Join(dir, "hub.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, fmt.Errorf("cannot lock %s, another hostwatch process is using this data directory; stop the hub first: %w", f.Name(), err)
	}
	return f, nil
}

func moveAside(path string) error {
	suffixes := []string{"", "-wal", "-shm"}
	for _, suffix := range suffixes {
		old := path + ".old" + suffix
		if _, err := os.Lstat(old); err == nil {
			return fmt.Errorf("%s already exists, move or delete it first", old)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	for _, suffix := range suffixes {
		if err := os.Rename(path+suffix, path+".old"+suffix); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

type Writer struct {
	db      *sql.DB
	queue   chan *write
	done    chan struct{}
	lock    *os.File
	commits atomic.Uint64

	checkpoints   *checkpointer
	checkpointing sync.Mutex
	writing       sync.Mutex
}

func (w *Writer) Commits() uint64 { return w.commits.Load() }

type write struct {
	ctx    context.Context
	fn     func(*Tx) error
	result chan error
}

type guardKey struct{ writer *Writer }

type guard struct {
	check   func(context.Context, *Tx) error
	refused func(error)
	spent   atomic.Bool
}

func (w *Writer) GuardFirstCommit(ctx context.Context, check func(context.Context, *Tx) error, refused func(error)) context.Context {
	return context.WithValue(ctx, guardKey{w}, &guard{check: check, refused: refused})
}

func (w *Writer) Unguarded(ctx context.Context) context.Context {
	return context.WithValue(ctx, guardKey{w}, (*guard)(nil))
}

func (w *Writer) Do(ctx context.Context, fn func(*Tx) error) error {
	g, _ := ctx.Value(guardKey{w}).(*guard)
	if g == nil || g.spent.Load() {
		return w.do(ctx, fn)
	}
	err := w.guarded(ctx, g, fn)
	if err == nil {
		g.spent.Store(true)
	}
	return err
}

func (w *Writer) Check(ctx context.Context) error {
	g, _ := ctx.Value(guardKey{w}).(*guard)
	if g == nil || g.spent.Load() {
		return nil
	}
	return w.guarded(ctx, g, func(*Tx) error { return nil })
}

func (w *Writer) guarded(ctx context.Context, g *guard, fn func(*Tx) error) error {
	var refusal error
	err := w.do(ctx, func(tx *Tx) error {
		if refusal = g.check(ctx, tx); refusal != nil {
			return refusal
		}
		return fn(tx)
	})
	if refusal != nil {
		g.refused(refusal)
	}
	return err
}

func (w *Writer) do(ctx context.Context, fn func(*Tx) error) error {
	job := &write{ctx, fn, make(chan error, 1)}
	select {
	case w.queue <- job:
		return <-job.result
	case <-ctx.Done():
		return ctx.Err()
	case <-w.done:
		return errClosed
	}
}

func (w *Writer) loop() {
	defer close(w.done)
	for job := range w.queue {
		if job == nil {
			return
		}
		w.run(job)
	}
}

func (w *Writer) run(job *write) {
	if c := w.checkpoints; c != nil && c.logIsFull() {
		c.copying.Lock()
		defer c.copying.Unlock()
	}
	w.writing.Lock()
	defer w.writing.Unlock()
	err := errors.New("sqlitex: write function exited its goroutine")
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("sqlitex: write panicked: %v\n%s", p, debug.Stack())
		}
		job.result <- err
	}()
	if err = inTx(job.ctx, w.db, nil, job.fn); err == nil {
		w.commits.Add(1)
		if w.checkpoints != nil {
			select {
			case w.checkpoints.committed <- struct{}{}:
			default:
			}
		}
	}
	if errors.Is(err, syscall.ENOSPC) {
		w.db.Exec("PRAGMA wal_checkpoint(PASSIVE)")
	}
}

func (w *Writer) close() error {
	var err error
	if w.checkpoints != nil {
		err = w.checkpoints.close()
	}
	select {
	case w.queue <- nil:
		<-w.done
	case <-w.done:
	}
	return errors.Join(err, w.db.Close())
}

type Reader struct{ db *sql.DB }

func (r *Reader) Do(ctx context.Context, fn func(*Tx) error) error {
	return inTx(ctx, r.db, &sql.TxOptions{ReadOnly: true}, fn)
}

func (r *Reader) VacuumInto(ctx context.Context, path string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := r.vacuum(ctx, path); err != nil {
		err = withCause(ctx, err)
		if ctx.Err() == nil {
			if source := r.damage(ctx); source != nil {
				err = fmt.Errorf("%w: %w", source, err)
			}
		}
		return errors.Join(err, os.Remove(path))
	}
	return nil
}

func (r *Reader) damage(ctx context.Context) error {
	var result string
	if err := r.db.QueryRowContext(ctx, "PRAGMA quick_check(1)").Scan(&result); err != nil {
		return corrupted(err)
	}
	if result != "ok" {
		return fmt.Errorf("%w: %s", ErrIntegrity, result)
	}
	return nil
}

func corrupted(err error) error {
	var failed *sqlite.Error
	if errors.As(err, &failed) && (failed.Code()&0xff == sqliteCorrupt || failed.Code()&0xff == sqliteNotADB) {
		return fmt.Errorf("%w: %w", ErrIntegrity, err)
	}
	return nil
}

func (r *Reader) vacuum(ctx context.Context, path string) error {
	conn, err := r.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, "PRAGMA synchronous = OFF"); err != nil {
		return err
	}
	_, err = conn.ExecContext(ctx, "VACUUM INTO ?", path)
	return err
}

func inTx(ctx context.Context, db *sql.DB, opts *sql.TxOptions, fn func(*Tx) error) (err error) {
	defer func() { err = withCause(ctx, err) }()
	tx, err := db.BeginTx(ctx, opts)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func withCause(ctx context.Context, err error) error {
	var failed *sqlite.Error
	if errors.As(err, &failed) && (failed.Code()&0xff == sqliteFull || failed.Code() == sqliteIOErrShmSize) {
		err = fmt.Errorf("%w: %w", syscall.ENOSPC, err)
	}
	if cause := ctx.Err(); err != nil && cause != nil && !errors.Is(err, cause) {
		return fmt.Errorf("%w: %w", cause, err)
	}
	return err
}
