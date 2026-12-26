package secrets

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"github.com/18cygnus/hostwatch/internal/clock"
)

const (
	lockPoll   = 100 * time.Millisecond
	fileName   = "master.key"
	envKey     = "HOSTWATCH_MASTER_KEY"
	envKeyFile = "HOSTWATCH_MASTER_KEY_FILE"
)

var (
	ErrNoKey  = errors.New("no master key")
	ErrConfig = errors.New("the master key configuration is not valid")
)

type refusal struct{ error }

func (r refusal) Is(target error) bool { return target == ErrConfig }

func (r refusal) Unwrap() error { return r.error }

func refuse(format string, args ...any) error { return refusal{fmt.Errorf(format, args...)} }

func Load(configDir string, lookup func(string) (string, bool)) (Key, string, error) {
	for _, name := range []string{envKey, envKeyFile} {
		if value, set := lookup(name); set && value == "" {
			return Key{}, "", refuse("%s is set but empty: give it a value or unset it", name)
		}
	}
	text, _ := lookup(envKey)
	mounted, _ := lookup(envKeyFile)
	switch {
	case text != "" && mounted != "":
		return Key{}, "", refuse("set %s or %s, not both", envKey, envKeyFile)
	case text != "":
		k, err := ParseRecovery(text)
		if err != nil {
			return Key{}, "", refuse("%s: %w", envKey, err)
		}
		return k, envKey, nil
	case mounted != "" && !filepath.IsAbs(mounted):
		return Key{}, "", refuse("%s must be an absolute path", envKeyFile)
	case mounted != "":
		k, err := readKey(mounted, false)
		if err != nil {
			return Key{}, "", fmt.Errorf("%s: %w", envKeyFile, err)
		}
		return k, mounted, nil
	}
	path := KeyFile(configDir)
	if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
		return Key{}, "", fmt.Errorf("%w: %s does not exist and neither %s nor %s is set", ErrNoKey, path, envKey, envKeyFile)
	}
	k, err := readKey(path, true)
	return k, path, err
}

func KeyFile(configDir string) string { return filepath.Join(configDir, fileName) }

func readKey(path string, private bool) (Key, error) {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return Key{}, refusal{err}
	}
	if err != nil {
		return Key{}, err
	}
	defer f.Close()
	if private {
		info, err := f.Stat()
		if err != nil {
			return Key{}, err
		}
		if err := checkPrivate(path, info, os.Geteuid()); err != nil {
			return Key{}, err
		}
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return Key{}, err
	}
	if len(data) == size && slices.ContainsFunc(data, binaryByte) {
		return newKey((*[size]byte)(data)), nil
	}
	k, err := ParseRecovery(string(data))
	if err != nil {
		return Key{}, refuse("%s: want %d raw bytes or a recovery key: %w", path, size, err)
	}
	return k, nil
}

func binaryByte(b byte) bool {
	return (b < ' ' || b > '~') && b != '\t' && b != '\r' && b != '\n'
}

func checkPrivate(path string, info fs.FileInfo, uid int) error {
	if owner := int(info.Sys().(*syscall.Stat_t).Uid); owner != uid {
		return refuse("%s is owned by uid %d but hostwatch runs as uid %d: run the command as the owner with `sudo -u '#%d'`, or, if uid %d should own the key, run `chown %d %s`", path, owner, uid, owner, uid, uid, path)
	}
	if mode := info.Mode().Perm(); mode&0o077 != 0 {
		return refuse("%s has mode %04o, other users can reach it: run `chmod 600 %s`", path, mode, path)
	}
	return nil
}

func Create(ctx context.Context, configDir string) (Key, error) {
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		return Key{}, err
	}
	dir, err := os.Open(configDir)
	if err != nil {
		return Key{}, err
	}
	defer dir.Close()
	if err := lock(ctx, dir); err != nil {
		return Key{}, fmt.Errorf("lock %s: %w", configDir, err)
	}
	path := filepath.Join(configDir, fileName)
	partial := path + ".tmp"
	if err := os.Remove(partial); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return Key{}, err
	}
	if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		return readKey(path, true)
	}
	raw := new([size]byte)
	rand.Read(raw[:])
	defer os.Remove(partial)
	if err := writeSynced(partial, raw[:]); err != nil {
		return Key{}, err
	}
	if err := os.Link(partial, path); err != nil {
		return Key{}, fmt.Errorf("cannot put a new key in %s, which must be on a filesystem with hard links: %w", configDir, err)
	}
	if err := dir.Sync(); err != nil {
		return Key{}, err
	}
	return newKey(raw), nil
}

func lock(ctx context.Context, dir *os.File) error {
	for first := true; ; first = false {
		err := syscall.Flock(int(dir.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			return err
		}
		if first {
			slog.Warn("waiting for another process to release its lock on the config folder", "folder", dir.Name())
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-clock.After(lockPoll):
		}
	}
}

func writeSynced(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	return errors.Join(err, f.Sync(), f.Close())
}

func CheckOutside(folder, configDir string, lookup func(string) (string, bool)) error {
	dir, err := filepath.Abs(resolve(folder))
	if err != nil {
		return err
	}
	own := filepath.Join(configDir, fileName)
	paths := []string{own}
	if mounted, _ := lookup(envKeyFile); mounted != "" {
		paths = append(paths, mounted)
	}
	for _, path := range paths {
		for _, form := range []string{path, resolve(path)} {
			absolute, err := filepath.Abs(form)
			if err != nil {
				return err
			}
			if rel, err := filepath.Rel(dir, absolute); err == nil && filepath.IsLocal(rel) {
				if _, err := os.Lstat(path); path == own && errors.Is(err, fs.ErrNotExist) {
					return refuse("the config folder %s is inside %s, which is copied with the data: use a config folder outside it", configDir, folder)
				}
				return refuse("the master key %s is inside %s, which is copied with the data: move the key", path, folder)
			}
		}
	}
	return nil
}

func resolve(path string) string {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real
	}
	if parent := filepath.Dir(path); parent != path {
		return filepath.Join(resolve(parent), filepath.Base(path))
	}
	return path
}
