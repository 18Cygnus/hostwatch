package backup

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"time"
)

const (
	databaseEntry = "hostwatch.db"
	manifestEntry = "manifest.json"
	maxDatabase   = 2 << 30
	maxManifest   = 64 << 10
	maxPadding    = 1 << 20
)

var errArchive = errors.New("backup: not a hostwatch archive")

type Manifest struct {
	FormatVersion int       `json:"format_version"`
	CreatedAt     time.Time `json:"created_at"`
	AppVersion    string    `json:"app_version"`
	SchemaVersion int       `json:"schema_version"`
	InstanceID    string    `json:"instance_id"`
	MasterKeyID   string    `json:"master_key_id"`
	SHA256        string    `json:"sha256"`
	SizeBytes     int64     `json:"size_bytes"`
	Trigger       string    `json:"trigger"`
	Previous      string    `json:"previous_app_version,omitzero"`
	DataDir       string    `json:"data_dir,omitzero"`
}

type interruptible struct {
	ctx context.Context
	r   io.Reader
}

func (i interruptible) Read(p []byte) (int, error) {
	if err := i.ctx.Err(); err != nil {
		return 0, err
	}
	return i.r.Read(p)
}

func write(ctx context.Context, path, database string, m Manifest) (sum string, size int64, err error) {
	source, err := os.Open(database)
	if err != nil {
		return "", 0, err
	}
	defer source.Close()
	info, err := source.Stat()
	if err != nil {
		return "", 0, err
	}
	if info.Size() > maxDatabase {
		return "", 0, errTooLarge
	}
	out, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", 0, err
	}
	defer out.Close()
	zipped := gzip.NewWriter(out)
	tarred := tar.NewWriter(zipped)
	entry := func(name string, size int64) error {
		return tarred.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: name, Size: size, Mode: 0o600, ModTime: m.CreatedAt})
	}
	if err := entry(databaseEntry, info.Size()); err != nil {
		return "", 0, err
	}
	hash := sha256.New()
	if m.SizeBytes, err = io.Copy(io.MultiWriter(tarred, hash), interruptible{ctx, source}); err != nil {
		return "", 0, err
	}
	m.SHA256 = hex.EncodeToString(hash.Sum(nil))
	text, err := json.Marshal(m)
	if err != nil {
		return "", 0, err
	}
	if err := entry(manifestEntry, int64(len(text))); err != nil {
		return "", 0, err
	}
	if _, err := tarred.Write(text); err != nil {
		return "", 0, err
	}
	if err := errors.Join(tarred.Close(), zipped.Close()); err != nil {
		return "", 0, err
	}
	if err := syncFile(out); err != nil {
		return "", 0, err
	}
	if size, err = out.Seek(0, io.SeekCurrent); err != nil {
		return "", 0, err
	}
	return m.SHA256, size, out.Close()
}

func read(ctx context.Context, archive io.Reader, database io.Writer) (m Manifest, sum string, size int64, err error) {
	zipped, err := gzip.NewReader(interruptible{ctx, archive})
	if err != nil {
		return m, "", 0, err
	}
	unpacked := io.LimitReader(zipped, maxDatabase+maxManifest+maxPadding)
	tarred := tar.NewReader(unpacked)
	seen := map[string]bool{}
	for {
		header, err := tarred.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return m, "", 0, err
		}
		if header.Typeflag != tar.TypeReg || seen[header.Name] {
			return m, "", 0, fmt.Errorf("%w: unexpected entry", errArchive)
		}
		seen[header.Name] = true
		switch {
		case header.Name == databaseEntry && header.Size <= maxDatabase:
			hash := sha256.New()
			if size, err = io.Copy(io.MultiWriter(database, hash), tarred); err != nil {
				return m, "", 0, err
			}
			sum = hex.EncodeToString(hash.Sum(nil))
		case header.Name == manifestEntry && header.Size <= maxManifest:
			if err := json.UnmarshalRead(tarred, &m); err != nil {
				return m, "", 0, fmt.Errorf("%w: %w", errArchive, err)
			}
		default:
			return m, "", 0, fmt.Errorf("%w: unexpected entry", errArchive)
		}
	}
	rest, err := io.Copy(io.Discard, io.LimitReader(unpacked, maxPadding+1))
	if err != nil {
		return m, "", 0, err
	}
	if !seen[databaseEntry] || !seen[manifestEntry] || rest > maxPadding {
		return m, "", 0, fmt.Errorf("%w: want %s and %s only", errArchive, databaseEntry, manifestEntry)
	}
	if m.FormatVersion != 1 {
		return m, "", 0, fmt.Errorf("%w: format %d needs a newer hostwatch", errArchive, m.FormatVersion)
	}
	return m, sum, size, nil
}

func check(ctx context.Context, path string) (m Manifest, size int64, err error) {
	f, err := os.Open(path)
	if err != nil {
		return m, 0, err
	}
	defer f.Close()
	m, sum, unpacked, err := read(ctx, f, io.Discard)
	if err != nil {
		return m, 0, err
	}
	if sum != m.SHA256 || unpacked != m.SizeBytes {
		return m, 0, fmt.Errorf("%w: the database is not the one the manifest names", errArchive)
	}
	info, err := os.Stat(path)
	if err != nil {
		return m, 0, err
	}
	return m, info.Size(), nil
}
