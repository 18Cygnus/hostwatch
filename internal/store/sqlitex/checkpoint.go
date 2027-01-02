package sqlitex

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"syscall"
	"time"

	"github.com/18cygnus/hostwatch/internal/clock"
)

const (
	checkpointFrames         = 2000
	holdWriterFrames         = 8000
	writerCheckpointFrames   = 16000
	checkpointPause          = time.Second
	frameBytes               = 4096 + 24
	largestLog               = writerCheckpointFrames * frameBytes
	roomForCheckpointsBeside = 4 * largestLog
)

var logLimits = []string{
	fmt.Sprintf("PRAGMA wal_autocheckpoint = %d", writerCheckpointFrames),
	fmt.Sprintf("PRAGMA journal_size_limit = %d", checkpointFrames*frameBytes),
}

type checkpointer struct {
	db        *sql.DB
	path      string
	committed chan struct{}
	stop      context.CancelFunc
	done      chan struct{}
	copying   sync.Mutex
}

func (w *Writer) checkpointBeside(path string) error {
	db, err := openPool(path, "?mode=rw", 1, func(context.Context, driver.Conn) error { return nil })
	if err != nil {
		return err
	}
	ctx, stop := context.WithCancel(context.Background())
	w.checkpoints = &checkpointer{db: db, path: path, committed: make(chan struct{}, 1), stop: stop, done: make(chan struct{})}
	go w.checkpointLoop(ctx, w.checkpoints)
	return nil
}

func (w *Writer) checkpointLoop(ctx context.Context, c *checkpointer) {
	defer close(c.done)
	var failures clock.Tally
	for {
		select {
		case <-ctx.Done():
			return
		case <-c.committed:
		}
		if err := w.WithoutCheckpoints(func() error { return c.pass(ctx, &w.writing) }); err != nil && ctx.Err() == nil {
			if n := failures.Add(clock.Real{}.Now(), 1); n > 0 {
				slog.Warn("checkpoint of metrics.db failed, the writer does it itself once metrics.db-wal reaches about 64 MB", "failures", n, "error", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-clock.After(checkpointPause):
		}
	}
}

func (c *checkpointer) logIsFull() bool {
	info, err := os.Stat(c.path + "-wal")
	return err == nil && info.Size() > largestLog
}

func (c *checkpointer) diskNearlyFull() bool {
	var disk syscall.Statfs_t
	return syscall.Statfs(c.path, &disk) == nil && nearlyFull(disk)
}

func nearlyFull(disk syscall.Statfs_t) bool {
	return disk.Bavail*uint64(disk.Frsize) < roomForCheckpointsBeside
}

func (w *Writer) checkpointItself(written error) {
	if !errors.Is(written, syscall.ENOSPC) {
		if w.checkpoints == nil || !w.checkpoints.diskNearlyFull() {
			return
		}
		if frames, _, err := checkpoint(context.Background(), w.db, "NOOP"); err != nil || frames < checkpointFrames {
			return
		}
	}
	checkpoint(context.Background(), w.db, "PASSIVE")
}

func (w *Writer) WithoutCheckpoints(do func() error) error {
	w.checkpointing.Lock()
	defer w.checkpointing.Unlock()
	return do()
}

func (c *checkpointer) pass(ctx context.Context, writer sync.Locker) error {
	if c.diskNearlyFull() {
		return nil
	}
	_, behind, err := checkpoint(ctx, c.db, "NOOP")
	if behind < checkpointFrames {
		return err
	}
	if err := c.copy(ctx, &c.copying); err != nil {
		return err
	}
	frames, behind, err := checkpoint(ctx, c.db, "NOOP")
	if err != nil || behind == 0 {
		return err
	}
	if frames >= holdWriterFrames && behind < checkpointFrames {
		return c.copy(ctx, writer)
	}
	return c.copy(ctx, &c.copying)
}

func (c *checkpointer) copy(ctx context.Context, held sync.Locker) error {
	held.Lock()
	defer held.Unlock()
	_, _, err := checkpoint(ctx, c.db, "PASSIVE")
	return err
}

func checkpoint(ctx context.Context, db *sql.DB, mode string) (frames, behind int, err error) {
	var busy, copied int
	err = db.QueryRowContext(ctx, "PRAGMA wal_checkpoint("+mode+")").Scan(&busy, &frames, &copied)
	return frames, frames - copied, err
}

func (c *checkpointer) close() error {
	c.stop()
	<-c.done
	return c.db.Close()
}
