package metrics_test

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"

	"github.com/18cygnus/hostwatch/internal/store/metrics"
	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

func busyQueue(t *testing.T) (*metrics.Queue, func()) {
	t.Helper()
	db, err := sqlitex.Open(context.Background(), sqlitex.Options{Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	q := metrics.NewQueue(db.Metrics.Writer)
	running, release := make(chan struct{}), make(chan struct{})
	done, err := q.Add(0, func(*sqlitex.Tx) error {
		close(running)
		<-release
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	<-running
	finish := sync.OnceFunc(func() {
		close(release)
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	t.Cleanup(finish)
	return q, finish
}

func TestFR_METRIC_02_QueuedBatchesShareATransactionUpTo200Rows(t *testing.T) {
	q, release := busyQueue(t)
	var transactions [][]int
	var last *sqlitex.Tx
	var done []<-chan error
	for _, n := range []int{120, 80, 1, 250, 0, 40} {
		wait, err := q.Add(n, func(tx *sqlitex.Tx) error {
			if tx != last {
				last, transactions = tx, append(transactions, nil)
			}
			transactions[len(transactions)-1] = append(transactions[len(transactions)-1], n)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		done = append(done, wait)
	}
	release()
	for _, wait := range done {
		if err := <-wait; err != nil {
			t.Fatal(err)
		}
	}
	want := [][]int{{120, 80}, {1}, {250}, {0, 40}}
	if !slices.EqualFunc(transactions, want, slices.Equal) {
		t.Fatalf("transactions: %v, want %v", transactions, want)
	}
}

func TestH2_07_TheQueueHolds2048SamplesAndAlwaysTakesPresence(t *testing.T) {
	q, release := busyQueue(t)
	nothing := func(*sqlitex.Tx) error { return nil }
	add := func(n int, full bool) <-chan error {
		t.Helper()
		wait, err := q.Add(n, nothing)
		if errors.Is(err, metrics.ErrQueueFull) != full || !full && err != nil {
			t.Fatalf("Add(%d): %v", n, err)
		}
		return wait
	}
	add(2049, true)
	first := add(2000, false)
	add(49, true)
	second := add(48, false)
	add(1, true)
	presence := add(0, false)
	release()
	for _, wait := range []<-chan error{first, second, presence} {
		if err := <-wait; err != nil {
			t.Fatal(err)
		}
	}
	if err := <-add(2048, false); err != nil {
		t.Fatal(err)
	}
}

func TestFR_METRIC_02_AFailedWriteFailsEveryBatchInItsTransaction(t *testing.T) {
	q, release := busyQueue(t)
	broken := errors.New("broken")
	first, _ := q.Add(1, func(*sqlitex.Tx) error { return nil })
	second, _ := q.Add(1, func(*sqlitex.Tx) error { return broken })
	release()
	if !errors.Is(<-first, broken) || !errors.Is(<-second, broken) {
		t.Fatal("the failure did not reach every caller")
	}
}
