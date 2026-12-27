package backup

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/18cygnus/hostwatch/internal/store/sqlitex"
)

type member struct {
	header tar.Header
	body   []byte
}

func file(name string, body []byte) member {
	return member{tar.Header{Typeflag: tar.TypeReg, Name: name, Size: int64(len(body)), Mode: 0o600}, body}
}

func packed(t testing.TB, members ...member) []byte {
	t.Helper()
	var out bytes.Buffer
	zipped := gzip.NewWriter(&out)
	tarred := tar.NewWriter(zipped)
	for _, m := range members {
		if err := tarred.WriteHeader(&m.header); err != nil {
			t.Fatal(err)
		}
		if _, err := tarred.Write(m.body); err != nil && !errors.Is(err, tar.ErrWriteTooLong) {
			t.Fatal(err)
		}
	}
	tarred.Flush()
	if err := zipped.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func asMembers(t testing.TB, m Manifest, database []byte) []member {
	t.Helper()
	sum := sha256.Sum256(database)
	m.SHA256, m.SizeBytes = hex.EncodeToString(sum[:]), int64(len(database))
	text, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return []member{file("hostwatch.db", database), file("manifest.json", text)}
}

func altered(t testing.TB, database []byte, statements ...string) []byte {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "hostwatch.db")
	if err := os.WriteFile(path, database, 0o600); err != nil {
		t.Fatal(err)
	}
	db, err := sqlitex.Open(context.Background(), sqlitex.Options{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	for _, statement := range statements {
		if err := db.Hostwatch.Writer.Do(context.Background(), func(tx *sqlitex.Tx) error {
			_, err := tx.Exec(statement)
			return err
		}); err != nil {
			t.Fatal(statement, err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	out, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func hostile(t testing.TB) (good []member, all map[string][]byte) {
	t.Helper()
	w := newWorld(t)
	populate(w)
	w.exec("ANALYZE")
	content := entries(t, w.archive())
	m, database := manifestOf(t, content), content["hostwatch.db"]
	good = asMembers(t, m, database)
	db, manifest := good[0], good[1]
	as := func(kind byte, name, link string) member {
		return member{header: tar.Header{Typeflag: kind, Name: name, Linkname: link, Mode: 0o600}}
	}
	renamed := func(of member, name string) member {
		of.header.Name = name
		return of
	}
	broken := bytes.Clone(database)
	for i := len(broken) / 2; i < len(broken); i += 512 {
		broken[i] ^= 0xff
	}
	newerSchema, older, lying := m, m, m
	newerSchema.SchemaVersion, older.SchemaVersion, lying.FormatVersion = 99, 0, 2
	other := func(statements ...string) []byte {
		return packed(t, asMembers(t, m, altered(t, database, statements...))...)
	}
	whole := packed(t, good...)
	all = map[string][]byte{
		"a third entry with ..":        packed(t, db, manifest, file("../x", []byte("x"))),
		"a third entry, absolute path": packed(t, db, manifest, file(filepath.Join(t.TempDir(), "x"), []byte("x"))),
		"a third entry":                packed(t, db, manifest, file("notes.txt", []byte("x"))),
		"database under ..":            packed(t, renamed(db, "../hostwatch.db"), manifest),
		"database under ./":            packed(t, renamed(db, "./hostwatch.db"), manifest),
		"database at an absolute path": packed(t, renamed(db, "/hostwatch.db"), manifest),
		"a symlink first":              packed(t, as(tar.TypeSymlink, "x", "/etc/passwd"), db, manifest),
		"the database is a symlink":    packed(t, as(tar.TypeSymlink, "hostwatch.db", "/etc/passwd"), manifest),
		"the database is a hard link":  packed(t, as(tar.TypeLink, "hostwatch.db", "/etc/passwd"), manifest),
		"the database is a device":     packed(t, as(tar.TypeChar, "hostwatch.db", ""), manifest),
		"the database is a pipe":       packed(t, as(tar.TypeFifo, "hostwatch.db", ""), manifest),
		"a database of another kind":   packed(t, member{tar.Header{Typeflag: tar.TypeCont, Name: "hostwatch.db", Size: db.header.Size, Mode: 0o600}, db.body}, manifest),
		"a folder":                     packed(t, as(tar.TypeDir, "d/", ""), db, manifest),
		"two databases":                packed(t, db, db, manifest),
		"two manifests":                packed(t, db, manifest, manifest),
		"no manifest":                  packed(t, db),
		"no database":                  packed(t, manifest),
		"nothing":                      packed(t),
		"not gzip":                     []byte("PK\x03\x04 this is a zip"),
		"empty file":                   {},
		"cut short":                    whole[:len(whole)/2],
		"cut near the end":             whole[:len(whole)-9],
		"a second gzip stream":         append(slices.Clone(whole), packed(t, file("y", bytes.Repeat([]byte("y"), 2<<20)))...),
		"a database over 2 GiB":        packed(t, member{header: tar.Header{Typeflag: tar.TypeReg, Name: "hostwatch.db", Size: maxDatabase + 1, Format: tar.FormatPAX}}),
		"a manifest over 64 KiB":       packed(t, db, file("manifest.json", append(bytes.Clone(manifest.body), bytes.Repeat([]byte(" "), 64<<10)...))),
		"a manifest that is not JSON":  packed(t, db, file("manifest.json", []byte("{"))),
		"a manifest of a newer format": packed(t, asMembers(t, lying, database)...),
		"a wrong checksum":             packed(t, file("hostwatch.db", altered(t, database, "UPDATE hosts SET name = 'other' WHERE name = 'host-0'")), manifest),
		"a newer schema":               packed(t, asMembers(t, newerSchema, database)...),
		"no schema version":            packed(t, asMembers(t, older, database)...),
		"not a database":               packed(t, asMembers(t, m, []byte(strings.Repeat("junk", 4096)))...),
		"a damaged database":           packed(t, asMembers(t, m, broken)...),
		"another application_id":       other("PRAGMA application_id = 1"),
		"a foreign trigger":            other("CREATE TRIGGER evil AFTER INSERT ON sessions BEGIN UPDATE users SET role = 'admin'; END"),
		"a foreign view":               other("CREATE VIEW evil AS WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n) SELECT i FROM n"),
		"a foreign table":              other("CREATE TABLE evil (x)"),
		"a foreign index":              other("CREATE INDEX evil ON users (display_name)"),
		"a virtual table":              other("CREATE VIRTUAL TABLE evil USING fts5(x)"),
		"a virtual table with a name of SQLite's own": other("PRAGMA writable_schema = ON",
			"INSERT INTO sqlite_schema VALUES ('table', 'sqlite_x', 'sqlite_x', 0, 'CREATE VIRTUAL TABLE sqlite_x USING fts5vocab(a, ''row'')')"),
		"a virtual table for the statistics": other("DROP TABLE sqlite_stat4", "PRAGMA writable_schema = ON",
			"INSERT INTO sqlite_schema VALUES ('table', 'sqlite_stat4', 'sqlite_stat4', 0, 'CREATE VIRTUAL TABLE sqlite_stat4 USING fts5vocab(a, ''row'')')"),
		"a missing trigger":            other("DROP TRIGGER users_keep_last_admin_on_delete"),
		"a changed trigger":            other("DROP TRIGGER users_keep_last_admin_on_delete", "CREATE TRIGGER users_keep_last_admin_on_delete BEFORE DELETE ON users BEGIN SELECT 1; END"),
		"a view for schema_migrations": other("ALTER TABLE schema_migrations RENAME TO old", "CREATE VIEW schema_migrations AS SELECT 1 AS version"),
	}
	return good, all
}

func TestFR_BACKUP_10_6_AC_SEC_15_B3_03_AHostileArchiveChangesNothing(t *testing.T) {
	good, all := hostile(t)
	root := t.TempDir()
	data := filepath.Join(root, "data")
	if err := os.Mkdir(data, 0o700); err != nil {
		t.Fatal(err)
	}
	old := hubIn(t, data)
	old.exec("INSERT INTO tags (id, name) VALUES (?, 'the-old-hub')", id("tag", 1))
	old.stop()
	config := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "good.tar.gz"), packed(t, good...), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Restore(t.Context(), options(filepath.Join(root, "good.tar.gz"), t.TempDir(), config)); err != nil {
		t.Fatal("the archive the others are made from does not restore:", err)
	}
	if err := os.WriteFile(filepath.Join(data, "hub.lock"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	before := folder(t, data)
	for name, content := range all {
		t.Run(name, func(t *testing.T) {
			archive := filepath.Join(t.TempDir(), "backup.tar.gz")
			if err := os.WriteFile(archive, content, 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := Restore(t.Context(), options(archive, data, config))
			if !errors.Is(err, errArchive) && !errors.Is(err, sqlitex.ErrIntegrity) && !errors.Is(err, sqlitex.ErrNewer) &&
				!errors.Is(err, gzip.ErrHeader) && !errors.Is(err, gzip.ErrChecksum) && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
				t.Fatal(err)
			}
			if after := folder(t, data); after != before {
				t.Fatalf("%s\nwas\n%s", after, before)
			}
			if got := files(t, root); !slices.Equal(got, []string{"data", "good.tar.gz"}) {
				t.Fatal(got)
			}
		})
	}
	for _, name := range []string{"a third entry with ..", "a symlink first", "cut short"} {
		archive, empty := filepath.Join(t.TempDir(), "backup.tar.gz"), t.TempDir()
		if err := os.WriteFile(archive, all[name], 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Restore(t.Context(), options(archive, empty, config)); err == nil || len(files(t, empty)) != 0 {
			t.Fatal(name, "wrote into the data folder", files(t, empty), err)
		}
	}
	if len(all) < 20 {
		t.Fatal(len(all))
	}
}

func TestFR_BACKUP_10_6_AC_SEC_15_AnArchiveThatUnpacksPastTheLimitIsRefused(t *testing.T) {
	source := newWorld(t)
	populate(source)
	good, err := os.ReadFile(source.archive())
	if err != nil {
		t.Fatal(err)
	}
	var header bytes.Buffer
	if err := tar.NewWriter(&header).WriteHeader(&tar.Header{Name: "x", PAXRecords: map[string]string{"comment": strings.Repeat("a", 1<<20-1024)}}); err != nil {
		t.Fatal(err)
	}
	filler := header.Bytes()[:header.Len()-512]
	var zipped bytes.Buffer
	out := gzip.NewWriter(&zipped)
	out.Write(filler)
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
	const pastTheLimit = 2<<30 + 64<<20
	padded := append(bytes.Repeat(zipped.Bytes(), pastTheLimit/len(filler)), good...)
	config := t.TempDir()
	for name, content := range map[string][]byte{"as made": good, "padded": padded} {
		archive, data := filepath.Join(t.TempDir(), "backup.tar.gz"), t.TempDir()
		if err := os.WriteFile(archive, content, 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := Restore(t.Context(), options(archive, data, config))
		switch {
		case name == "as made" && err != nil:
			t.Fatal(err)
		case name == "padded" && (!errors.Is(err, io.ErrUnexpectedEOF) || len(files(t, data)) != 0):
			t.Fatal("unpacked without end:", err, files(t, data))
		}
	}
}

func FuzzFR_BACKUP_10_B3_03_ReadingAnArchive(f *testing.F) {
	entry := func(name string, body []byte) member { return file(name, body) }
	manifest := []byte(`{"format_version":1,"schema_version":1,"sha256":"2d711642b726b04401627ca9fbac32f5c8530fb1903cc4db02258717921a4881","size_bytes":1}`)
	good := packed(f, entry("hostwatch.db", []byte("x")), entry("manifest.json", manifest))
	f.Add(good)
	f.Add(packed(f, entry("../x", []byte("x"))))
	unzipped, err := gzip.NewReader(bytes.NewReader(good))
	if err != nil {
		f.Fatal(err)
	}
	raw, err := io.ReadAll(unzipped)
	if err != nil {
		f.Fatal(err)
	}
	f.Add(raw)
	f.Fuzz(func(t *testing.T, data []byte) {
		dir := t.TempDir()
		var zipped bytes.Buffer
		out := gzip.NewWriter(&zipped)
		out.Write(data)
		out.Close()
		for name, content := range map[string][]byte{"as-is": data, "zipped": zipped.Bytes()} {
			path := filepath.Join(dir, name)
			if err := os.WriteFile(path, content, 0o600); err != nil {
				t.Fatal(err)
			}
			var database bytes.Buffer
			if _, _, size, err := read(t.Context(), bytes.NewReader(content), &database); err == nil && (size != int64(database.Len()) || size > maxDatabase) {
				t.Fatal(size, database.Len())
			}
		}
		if got := files(t, dir); len(got) != 2 {
			t.Fatal(got)
		}
	})
}
