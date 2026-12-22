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

func busyQueue(t *testing.T) (*sqlitex.DB, *metrics.Queue, func()) {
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
	return db, q, finish
}

func TestFR_METRIC_02_QueuedBatchesShareATransactionUpTo200Rows(t *testing.T) {
	_, q, release := busyQueue(t)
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
	_, q, release := busyQueue(t)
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

func insert(tx *sqlitex.Tx, host string) error {
	_, err := tx.Exec("INSERT INTO host_presence (host_id, last_seen_at) VALUES (?, 1)", host)
	return err
}

func stored(t *testing.T, db *sqlitex.DB) (hosts []string) {
	t.Helper()
	err := db.Metrics.Reader.Do(context.Background(), func(tx *sqlitex.Tx) error {
		rows, err := tx.Query("SELECT host_id FROM host_presence ORDER BY host_id")
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var host string
			if err := rows.Scan(&host); err != nil {
				return err
			}
			hosts = append(hosts, host)
		}
		return rows.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	return hosts
}

func TestFR_METRIC_02_AFailedBatchDoesNotFailItsNeighbours(t *testing.T) {
	db, q, release := busyQueue(t)
	broken := errors.New("broken")
	first, _ := q.Add(1, func(tx *sqlitex.Tx) error { return insert(tx, "a") })
	second, _ := q.Add(1, func(tx *sqlitex.Tx) error { return errors.Join(insert(tx, "b"), broken) })
	third, _ := q.Add(1, func(tx *sqlitex.Tx) error { return insert(tx, "c") })
	release()
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	if err := <-second; !errors.Is(err, broken) {
		t.Fatal(err)
	}
	if err := <-third; err != nil {
		t.Fatal(err)
	}
	if got := stored(t, db); !slices.Equal(got, []string{"a", "c"}) {
		t.Fatalf("stored %q", got)
	}
}

func TestFR_METRIC_02_ALostTransactionFailsEveryBatchAndStoresNothing(t *testing.T) {
	for name, poison := range map[string]struct {
		prepare string
		write   func(*sqlitex.Tx) error
	}{
		"rolled back by SQLite": {
			"CREATE TRIGGER poison BEFORE INSERT ON host_presence WHEN new.host_id = 'b' BEGIN SELECT RAISE(ROLLBACK, 'poison'); END",
			func(tx *sqlitex.Tx) error { return insert(tx, "b") },
		},
		"disk full": {
			"PRAGMA max_page_count = 1",
			func(tx *sqlitex.Tx) error {
				_, err := tx.Exec("INSERT INTO metrics_meta (key, value) VALUES ('k', hex(zeroblob(1000000)))")
				return err
			},
		},
		"rolled back and the error swallowed": {
			"CREATE TRIGGER poison BEFORE INSERT ON host_presence WHEN new.host_id = 'b' BEGIN SELECT RAISE(ROLLBACK, 'poison'); END",
			func(tx *sqlitex.Tx) error {
				insert(tx, "b")
				return nil
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			db, q, release := busyQueue(t)
			prepare, _ := q.Add(200, func(tx *sqlitex.Tx) error {
				_, err := tx.Exec(poison.prepare)
				return err
			})
			first, _ := q.Add(1, func(tx *sqlitex.Tx) error { return insert(tx, "a") })
			second, _ := q.Add(1, poison.write)
			third, _ := q.Add(1, func(tx *sqlitex.Tx) error { return insert(tx, "c") })
			release()
			if err := <-prepare; err != nil {
				t.Fatal(err)
			}
			for i, done := range []<-chan error{first, second, third} {
				err := <-done
				if err == nil {
					t.Fatalf("batch %d was told it is stored", i)
				}
				t.Log(err)
			}
			if got := stored(t, db); got != nil {
				t.Fatalf("stored %q", got)
			}
			after, _ := q.Add(1, func(tx *sqlitex.Tx) error {
				for _, repair := range []string{"DROP TRIGGER IF EXISTS poison", "PRAGMA max_page_count = 1000000"} {
					if _, err := tx.Exec(repair); err != nil {
						return err
					}
				}
				return insert(tx, "d")
			})
			if err := <-after; err != nil || !slices.Equal(stored(t, db), []string{"d"}) {
				t.Fatalf("the writer did not recover: %v", err)
			}
		})
	}
}
