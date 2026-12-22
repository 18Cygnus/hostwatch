package secrets

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"syscall"
)

const (
	fileName   = "master.key"
	envKey     = "HOSTWATCH_MASTER_KEY"
	envKeyFile = "HOSTWATCH_MASTER_KEY_FILE"
)

var ErrNoKey = errors.New("no master key")

func Load(configDir string, lookup func(string) (string, bool)) (Key, string, error) {
	for _, name := range []string{envKey, envKeyFile} {
		if value, set := lookup(name); set && value == "" {
			return Key{}, "", fmt.Errorf("%s is set but empty: give it a value or unset it", name)
		}
	}
	text, _ := lookup(envKey)
	mounted, _ := lookup(envKeyFile)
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
	if len(data) == size && slices.ContainsFunc(data, binaryByte) {
		return newKey((*[size]byte)(data)), nil
	}
	k, err := ParseRecovery(string(data))
	if err != nil {
		return Key{}, fmt.Errorf("%s: want %d raw bytes or a recovery key: %w", path, size, err)
	}
	return k, nil
}

func binaryByte(b byte) bool {
	return (b < ' ' || b > '~') && b != '\t' && b != '\r' && b != '\n'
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
		return Key{}, err
	}
	if err := dir.Sync(); err != nil {
		return Key{}, err
	}
	return newKey(raw), nil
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
	paths := []string{filepath.Join(configDir, fileName)}
	if mounted, _ := lookup(envKeyFile); mounted != "" {
		paths = append(paths, mounted)
	}
	for _, path := range paths {
		for _, form := range []string{path, resolve(path)} {
			absolute, err := filepath.Abs(form)
			if err != nil {
				return err
			}
			if within(absolute, dir) {
				return fmt.Errorf("the master key %s is inside %s, which is copied with the data: move the key", path, folder)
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
