package sqlitex

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"net/url"
	"os"
	"slices"
	"strings"

	"modernc.org/sqlite"
)

var newConnector = sqlite.NewConnector

var persistentPragmas = []string{"PRAGMA application_id", "PRAGMA journal_mode", "PRAGMA auto_vacuum"}

type connector struct {
	driver.Connector
	setup func(context.Context, driver.Conn) error
}

func (c connector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	if err := c.setup(ctx, conn); err != nil {
		conn.Close()
		return nil, err
	}
	return conn, nil
}

func openPool(path, query string, conns int, setup func(context.Context, driver.Conn) error) (*sql.DB, error) {
	base, err := newConnector(fileURI(path) + query)
	if err != nil {
		return nil, err
	}
	db := sql.OpenDB(connector{base, setup})
	db.SetMaxOpenConns(conns)
	db.SetMaxIdleConns(conns)
	return db, nil
}

func fileURI(path string) string {
	return (&url.URL{Scheme: "file", Path: path}).String()
}

func openWriter(ctx context.Context, path string, s schema, preUpgrade func(context.Context, File) error) (*Writer, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDONLY, 0o600)
	if err != nil {
		return nil, err
	}
	if err := f.Close(); err != nil {
		return nil, err
	}
	db, err := openPool(path, "?_txlock=immediate", 1, func(ctx context.Context, conn driver.Conn) error {
		if err := checkOwner(ctx, conn, s.applicationID); err != nil {
			return err
		}
		return execAll(ctx, conn, s.pragmas)
	})
	if err != nil {
		return nil, err
	}
	w := &Writer{db: db, queue: make(chan *write, writeQueueSize), done: make(chan struct{})}
	go w.loop()
	var hook func() error
	if preUpgrade != nil {
		hook = func() error {
			r, err := openReader(ctx, path, s, 1, "")
			if err != nil {
				return err
			}
			defer r.db.Close()
			return preUpgrade(ctx, File{w, r})
		}
	}
	if err := migrate(ctx, db, s.migrations, hook); err != nil {
		w.close()
		return nil, err
	}
	return w, nil
}

func openReader(ctx context.Context, path string, s schema, conns int, attachPath string) (*Reader, error) {
	pragmas := slices.DeleteFunc(slices.Clone(s.pragmas), func(p string) bool {
		return slices.ContainsFunc(persistentPragmas, func(prefix string) bool { return strings.HasPrefix(p, prefix) })
	})
	db, err := openPool(path, "?mode=ro", conns, func(ctx context.Context, conn driver.Conn) error {
		if err := execAll(ctx, conn, pragmas); err != nil || attachPath == "" {
			return err
		}
		_, err := conn.(driver.ExecerContext).ExecContext(ctx, "ATTACH DATABASE ? AS metrics",
			[]driver.NamedValue{{Ordinal: 1, Value: fileURI(attachPath) + "?mode=ro"}})
		return err
	})
	if err != nil {
		return nil, err
	}
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, err
	}
	return &Reader{db}, nil
}

func execAll(ctx context.Context, conn driver.Conn, statements []string) error {
	for _, s := range statements {
		if _, err := conn.(driver.ExecerContext).ExecContext(ctx, s, nil); err != nil {
			return fmt.Errorf("%s: %w", s, err)
		}
	}
	return nil
}

func checkOwner(ctx context.Context, conn driver.Conn, want int64) error {
	rows, err := conn.(driver.QueryerContext).QueryContext(ctx,
		"SELECT application_id, (SELECT count(*) FROM sqlite_schema) FROM pragma_application_id", nil)
	if err != nil {
		return err
	}
	defer rows.Close()
	values := make([]driver.Value, 2)
	if err := rows.Next(values); err != nil {
		return err
	}
	if id, objects := values[0].(int64), values[1].(int64); id != want && (id != 0 || objects != 0) {
		return fmt.Errorf("not the expected hostwatch database: application_id is %d, want %d", id, want)
	}
	return nil
}
