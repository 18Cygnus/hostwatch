package metrics

import (
	"cmp"
	"context"
	"errors"
	"sync"

	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

const (
	maxQueued = 2048
	batchRows = 200
)

var ErrQueueFull = errors.New("sample queue is full")

type Queue struct {
	writer *sqlitex.Writer

	mu       sync.Mutex
	waiting  []job
	queued   int
	flushing bool
}

type job struct {
	rows   int
	write  func(*sqlitex.Tx) error
	failed []func(error)
	done   chan error
}

func NewQueue(w *sqlitex.Writer) *Queue { return &Queue{writer: w} }

func (q *Queue) Add(rows int, write func(*sqlitex.Tx) error, failed ...func(error)) (<-chan error, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if rows > 0 && q.queued+rows > maxQueued {
		return nil, ErrQueueFull
	}
	done := make(chan error, 1)
	q.waiting = append(q.waiting, job{rows, write, failed, done})
	q.queued += rows
	if !q.flushing {
		q.flushing = true
		go q.flush()
	}
	return done, nil
}

func (q *Queue) flush() {
	for batch := q.take(); batch != nil; batch = q.take() {
		own := make([]error, len(batch))
		err := q.writer.Do(context.Background(), func(tx *sqlitex.Tx) (err error) {
			for i, j := range batch {
				if own[i], err = isolated(tx, j.write); err != nil {
					return err
				}
			}
			return nil
		})
		for i, j := range batch {
			result := cmp.Or(own[i], err)
			for _, report := range j.failed {
				if result != nil {
					report(result)
				}
			}
			j.done <- result
		}
	}
}

func isolated(tx *sqlitex.Tx, write func(*sqlitex.Tx) error) (own, lost error) {
	if _, err := tx.Exec("SAVEPOINT job"); err != nil {
		return nil, err
	}
	if own = write(tx); own != nil {
		if _, err := tx.Exec("ROLLBACK TO job"); err != nil {
			return own, errors.Join(own, err)
		}
	}
	_, lost = tx.Exec("RELEASE job")
	return own, lost
}

func (q *Queue) take() []job {
	q.mu.Lock()
	defer q.mu.Unlock()
	n, rows := 0, 0
	for n < len(q.waiting) && (n == 0 || rows+q.waiting[n].rows <= batchRows) {
		rows += q.waiting[n].rows
		n++
	}
	if n == 0 {
		q.flushing = false
		return nil
	}
	batch := q.waiting[:n:n]
	q.waiting = q.waiting[n:]
	q.queued -= rows
	return batch
}
