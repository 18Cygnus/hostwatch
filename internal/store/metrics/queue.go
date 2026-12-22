package metrics

import (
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
	rows  int
	write func(*sqlitex.Tx) error
	done  chan error
}

func NewQueue(w *sqlitex.Writer) *Queue { return &Queue{writer: w} }

func (q *Queue) Add(rows int, write func(*sqlitex.Tx) error) (<-chan error, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if rows > 0 && q.queued+rows > maxQueued {
		return nil, ErrQueueFull
	}
	done := make(chan error, 1)
	q.waiting = append(q.waiting, job{rows, write, done})
	q.queued += rows
	if !q.flushing {
		q.flushing = true
		go q.flush()
	}
	return done, nil
}

func (q *Queue) flush() {
	for batch := q.take(); batch != nil; batch = q.take() {
		err := q.writer.Do(context.Background(), func(tx *sqlitex.Tx) error {
			for _, j := range batch {
				if err := j.write(tx); err != nil {
					return err
				}
			}
			return nil
		})
		for _, j := range batch {
			j.done <- err
		}
	}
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
