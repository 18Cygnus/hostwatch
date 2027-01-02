package sqlitex

import (
	"context"
	"database/sql/driver"
	"runtime"
	"strings"
	"sync"
	"testing"
)

type sqliteConn interface {
	driver.Conn
	driver.ConnBeginTx
	driver.ConnPrepareContext
	driver.ExecerContext
	driver.QueryerContext
	driver.Pinger
	driver.SessionResetter
	driver.Validator
}

type spy struct {
	mu                               sync.Mutex
	writeTx, writeConns              map[string]int
	maxWriteTx, maxWriteConns, begun map[string]int
}

func (s *spy) add(open, peak map[string]int, file string, delta int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	open[file] += delta
	peak[file] = max(peak[file], open[file])
}

type spyConnector struct {
	driver.Connector
	spy      *spy
	file     string
	readOnly bool
}

func (c spyConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	if !c.readOnly {
		c.spy.add(c.spy.writeConns, c.spy.maxWriteConns, c.file, 1)
	}
	return &spyConn{conn.(sqliteConn), c}, nil
}

type spyConn struct {
	sqliteConn
	c spyConnector
}

func (c *spyConn) Close() error {
	if !c.c.readOnly {
		c.c.spy.add(c.c.spy.writeConns, c.c.spy.maxWriteConns, c.c.file, -1)
	}
	return c.sqliteConn.Close()
}

func (c *spyConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	tx, err := c.sqliteConn.BeginTx(ctx, opts)
	if err != nil || opts.ReadOnly {
		return tx, err
	}
	s := c.c.spy
	s.add(s.writeTx, s.maxWriteTx, c.c.file, 1)
	s.mu.Lock()
	s.begun[c.c.file]++
	s.mu.Unlock()
	return spyTx{tx, s, c.c.file}, nil
}

type spyTx struct {
	driver.Tx
	spy  *spy
	file string
}

func (t spyTx) done() { t.spy.add(t.spy.writeTx, t.spy.maxWriteTx, t.file, -1) }

func (t spyTx) Commit() error {
	defer t.done()
	return t.Tx.Commit()
}

func (t spyTx) Rollback() error {
	defer t.done()
	return t.Tx.Rollback()
}

func installSpy(t *testing.T) *spy {
	s := &spy{writeTx: map[string]int{}, writeConns: map[string]int{}, maxWriteTx: map[string]int{}, maxWriteConns: map[string]int{}, begun: map[string]int{}}
	original := newConnector
	newConnector = func(dsn string) (driver.Connector, error) {
		base, err := original(dsn)
		if err != nil {
			return nil, err
		}
		file, query, _ := strings.Cut(dsn, "?")
		file = file[strings.LastIndex(file, "/")+1:]
		if strings.Contains(query, "mode=rw") {
			file += " checkpoints"
		}
		return spyConnector{base, s, file, strings.Contains(query, "mode=ro")}, nil
	}
	t.Cleanup(func() { newConnector = original })
	return s
}

type cancellingConnector struct {
	driver.Connector
	cancel func()
}

func (c cancellingConnector) Connect(ctx context.Context) (driver.Conn, error) {
	c.cancel()
	return c.Connector.Connect(ctx)
}

func cancelOnConnect(t *testing.T, match string, cancel func()) {
	original := newConnector
	newConnector = func(dsn string) (driver.Connector, error) {
		base, err := original(dsn)
		if err != nil || !strings.Contains(dsn, match) {
			return base, err
		}
		return cancellingConnector{base, cancel}, nil
	}
	t.Cleanup(func() { newConnector = original })
}

func TestFR_HUB_08_F2_03_OneWriteTransactionPerFile(t *testing.T) {
	s := installSpy(t)
	db := openDB(t, Options{})
	for _, f := range files(db) {
		exec(t, f.Writer, "CREATE TABLE k (n INTEGER) STRICT")
	}
	var wg sync.WaitGroup
	for i := range 50 {
		for _, f := range files(db) {
			wg.Go(func() {
				err := f.Writer.Do(context.Background(), func(tx *Tx) error {
					runtime.Gosched()
					_, err := tx.Exec("INSERT INTO k VALUES (?)", i)
					return err
				})
				if err != nil {
					t.Error(err)
				}
			})
			wg.Go(func() {
				err := f.Reader.Do(context.Background(), func(tx *Tx) error {
					_, err := tx.Exec("SELECT count(*) FROM k")
					return err
				})
				if err != nil {
					t.Error(err)
				}
			})
		}
	}
	wg.Wait()
	for _, file := range []string{"hostwatch.db", "metrics.db"} {
		if s.begun[file] < 50 {
			t.Errorf("%s: spy saw %d write transactions, want at least 50", file, s.begun[file])
		}
		if s.maxWriteTx[file] != 1 {
			t.Errorf("%s: %d write transactions were open at once", file, s.maxWriteTx[file])
		}
		if s.maxWriteConns[file] != 1 {
			t.Errorf("%s: %d writable connections were open at once", file, s.maxWriteConns[file])
		}
	}
	if apart := "metrics.db checkpoints"; s.maxWriteConns[apart] != 1 || s.begun[apart] != 0 || s.maxWriteConns["hostwatch.db checkpoints"] != 0 {
		t.Error("beside the writers: ", s.maxWriteConns, s.begun)
	}
}
