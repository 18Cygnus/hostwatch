package secrets

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

const (
	fileName   = "master.key"
	envKey     = "HOSTWATCH_MASTER_KEY"
	envKeyFile = "HOSTWATCH_MASTER_KEY_FILE"
)

var ErrNoKey = errors.New("no master key")

func Load(configDir string, getenv func(string) string) (Key, string, error) {
	text, mounted := getenv(envKey), getenv(envKeyFile)
	switch {
	case text != "" && mounted != "":
		return Key{}, "", fmt.Errorf("set %s or %s, not both", envKey, envKeyFile)
	case text != "":
		k, err := ParseRecovery(text)
		if err != nil {
			return Key{}, "", fmt.Errorf("%s: %w", envKey, err)
		}
		return k, envKey, nil
	case mounted != "" && !filepath.IsAbs(mounted):
		return Key{}, "", fmt.Errorf("%s must be an absolute path", envKeyFile)
	case mounted != "":
		k, err := readKey(mounted, false)
		if err != nil {
			return Key{}, "", fmt.Errorf("%s: %w", envKeyFile, err)
		}
		return k, mounted, nil
	}
	path := filepath.Join(configDir, fileName)
	if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
		return Key{}, "", fmt.Errorf("%w: %s does not exist and neither %s nor %s is set", ErrNoKey, path, envKey, envKeyFile)
	}
	k, err := readKey(path, true)
	return k, path, err
}

func readKey(path string, private bool) (Key, error) {
	f, err := os.Open(path)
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
	if len(data) == size {
		return newKey((*[size]byte)(data)), nil
	}
	k, err := ParseRecovery(string(data))
	if err != nil {
		return Key{}, fmt.Errorf("%s: want %d raw bytes or a recovery key: %w", path, size, err)
	}
	return k, nil
}

func checkPrivate(path string, info fs.FileInfo, uid int) error {
	if owner := int(info.Sys().(*syscall.Stat_t).Uid); owner != uid {
		return fmt.Errorf("%s is owned by uid %d but hostwatch runs as uid %d: run the command as the owner with `sudo -u '#%d'`, or, if uid %d should own the key, run `chown %d %s`", path, owner, uid, owner, uid, uid, path)
	}
	if mode := info.Mode().Perm(); mode&0o077 != 0 {
		return fmt.Errorf("%s has mode %04o, other users can reach it: run `chmod 600 %s`", path, mode, path)
	}
	return nil
}

func Create(configDir string) (Key, error) {
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		return Key{}, err
	}
	dir, err := os.Open(configDir)
	if err != nil {
		return Key{}, err
	}
	defer dir.Close()
	if err := syscall.Flock(int(dir.Fd()), syscall.LOCK_EX); err != nil {
		return Key{}, fmt.Errorf("lock %s: %w", configDir, err)
	}
	path := filepath.Join(configDir, fileName)
	if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		return readKey(path, true)
	}
	raw := new([size]byte)
	rand.Read(raw[:])
	partial := path + ".tmp"
	if err := writeSynced(partial, raw[:]); err != nil {
		os.Remove(partial)
		return Key{}, err
	}
	if err := os.Rename(partial, path); err != nil {
		return Key{}, err
	}
	if err := dir.Sync(); err != nil {
		return Key{}, err
	}
	return newKey(raw), nil
}

func writeSynced(path string, data []byte) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	return errors.Join(err, f.Sync(), f.Close())
}

func CheckOutside(backupDir, configDir string, getenv func(string) string) error {
	backup, err := filepath.Abs(resolve(backupDir))
	if err != nil {
		return err
	}
	paths := []string{filepath.Join(configDir, fileName)}
	if mounted := getenv(envKeyFile); mounted != "" {
		paths = append(paths, mounted)
	}
	for _, path := range paths {
		for _, form := range []string{path, resolve(path)} {
			absolute, err := filepath.Abs(form)
			if err != nil {
				return err
			}
			if within(absolute, backup) {
				return fmt.Errorf("the master key %s is inside the backup folder %s: move the key or change the backup folder", path, backupDir)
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

func within(path, dir string) bool {
	if path == dir || sameFile(path, dir) {
		return true
	}
	parent := filepath.Dir(path)
	return parent != path && within(parent, dir)
}

func sameFile(a, b string) bool {
	x, errX := os.Stat(a)
	y, errY := os.Stat(b)
	return errX == nil && errY == nil && os.SameFile(x, y)
}
