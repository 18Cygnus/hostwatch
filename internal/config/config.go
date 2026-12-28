package config

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/pelletier/go-toml/v2"
)

type Hub struct {
	Listen           string
	ConfigDir        string
	DataDir          string
	PublicURL        string
	TrustedProxies   []netip.Prefix
	LogLevel         slog.Level
	LogFormat        string
	CheckConcurrency int
	DBReaders        int
	ResetMetrics     bool
}

var defaults = map[string]string{
	"listen":            "127.0.0.1:8080",
	"config_dir":        "/etc/hostwatch",
	"data_dir":          "/var/lib/hostwatch",
	"public_url":        "",
	"trusted_proxies":   "",
	"log_level":         "info",
	"log_format":        "text",
	"check_concurrency": "64",
	"db_readers":        "2",
}

var ErrUsage = errors.New("invalid arguments")

func Usage() string {
	var b strings.Builder
	b.WriteString("usage: hw hub [flags]\n\nEvery flag but --reset-metrics also reads HOSTWATCH_<NAME> and, except --config-dir, a key in <config_dir>/hub.toml.\n\n")
	for _, name := range slices.Sorted(maps.Keys(defaults)) {
		fmt.Fprintf(&b, "  --%-18s default %q\n", strings.ReplaceAll(name, "_", "-"), defaults[name])
	}
	b.WriteString("  --reset-metrics    move metrics.db aside when it cannot be opened or migrated\n")
	return b.String()
}

var levels = map[string]slog.Level{
	"debug": slog.LevelDebug,
	"info":  slog.LevelInfo,
	"warn":  slog.LevelWarn,
	"error": slog.LevelError,
}

func Load(args []string, getenv func(string) string, own ...func(*flag.FlagSet)) (Hub, error) {
	set := flag.NewFlagSet("hub", flag.ContinueOnError)
	set.SetOutput(io.Discard)
	for name := range defaults {
		set.String(strings.ReplaceAll(name, "_", "-"), "", "")
	}
	reset := set.Bool("reset-metrics", false, "")
	for _, add := range own {
		add(set)
	}
	if err := set.Parse(args); errors.Is(err, flag.ErrHelp) {
		return Hub{}, err
	} else if err != nil {
		return Hub{}, fmt.Errorf("%w: unknown flag, missing value or bad value (see --help)", ErrUsage)
	}
	if set.NArg() > 0 {
		return Hub{}, fmt.Errorf("%w: unexpected argument (see --help)", ErrUsage)
	}
	flags, env := map[string]string{}, map[string]string{}
	set.Visit(func(f *flag.Flag) { flags[strings.ReplaceAll(f.Name, "-", "_")] = f.Value.String() })
	for name := range defaults {
		if v := getenv("HOSTWATCH_" + strings.ToUpper(name)); v != "" {
			env[name] = v
		}
	}
	dir := pick("config_dir", flags, env, defaults)
	if dir == "" {
		return Hub{}, errors.New("config_dir: must not be empty")
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return Hub{}, fmt.Errorf("config_dir: %w", err)
	}
	file, err := readFile(filepath.Join(dir, "hub.toml"))
	if err != nil {
		return Hub{}, err
	}
	get := func(name string) string { return pick(name, flags, env, file, defaults) }

	h := Hub{
		Listen:       get("listen"),
		ConfigDir:    dir,
		DataDir:      get("data_dir"),
		PublicURL:    get("public_url"),
		LogFormat:    get("log_format"),
		ResetMetrics: *reset,
	}
	var errs []error
	check := func(name string, err error) {
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", name, err))
		}
	}
	check("listen", validListen(h.Listen))
	check("data_dir", nonEmpty(h.DataDir))
	if h.DataDir != "" {
		h.DataDir, err = filepath.Abs(h.DataDir)
		check("data_dir", err)
	}
	if h.PublicURL != "" {
		origin, ok := PublicOrigin(h.PublicURL)
		if !ok {
			check("public_url", errors.New("must be an http or https origin with no path, such as https://hub.example.net or http://192.168.1.5:8080; write a non-ASCII name in its xn-- form"))
		}
		h.PublicURL = origin
	}
	if h.LogFormat != "text" && h.LogFormat != "json" {
		check("log_format", errors.New("must be text or json"))
	}
	var ok bool
	if h.LogLevel, ok = levels[get("log_level")]; !ok {
		check("log_level", errors.New("must be debug, info, warn or error"))
	}
	h.TrustedProxies, err = parsePrefixes(get("trusted_proxies"))
	check("trusted_proxies", err)
	h.CheckConcurrency, err = positive(get("check_concurrency"))
	check("check_concurrency", err)
	h.DBReaders, err = positive(get("db_readers"))
	check("db_readers", err)
	return h, errors.Join(errs...)
}

func pick(name string, layers ...map[string]string) string {
	for _, l := range layers {
		if v, ok := l[name]; ok {
			return v
		}
	}
	return ""
}

func readFile(path string) (map[string]string, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var raw map[string]any
	if err := toml.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	out := make(map[string]string, len(raw))
	for k, v := range raw {
		if _, known := defaults[k]; !known || k == "config_dir" {
			return nil, fmt.Errorf("%s: key %q is not allowed", path, k)
		}
		if out[k], err = fileValue(k, v); err != nil {
			return nil, fmt.Errorf("%s: %s: %w", path, k, err)
		}
	}
	return out, nil
}

func fileValue(key string, v any) (string, error) {
	switch key {
	case "check_concurrency", "db_readers":
		if n, ok := v.(int64); ok {
			return strconv.FormatInt(n, 10), nil
		}
		return "", fmt.Errorf("must be an integer, got %T", v)
	case "trusted_proxies":
		list, ok := v.([]any)
		parts := make([]string, len(list))
		for i, item := range list {
			parts[i], _ = item.(string)
			ok = ok && parts[i] != ""
		}
		if !ok {
			return "", errors.New("must be an array of strings")
		}
		return strings.Join(parts, ","), nil
	}
	if s, ok := v.(string); ok {
		return s, nil
	}
	return "", fmt.Errorf("must be a string, got %T", v)
}

func validListen(s string) error {
	_, port, err := net.SplitHostPort(s)
	if err != nil {
		return err
	}
	_, err = strconv.ParseUint(port, 10, 16)
	return err
}

func nonEmpty(s string) error {
	if s == "" {
		return errors.New("must not be empty")
	}
	return nil
}

var (
	originText  = regexp.MustCompile(`^(https?)://([a-z0-9._-]+|\[[0-9a-f:.]+\])(?::([1-9][0-9]{0,4}))?$`)
	addressText = regexp.MustCompile(`^\[|(^|\.)([0-9]+|0x[0-9a-f]*)\.?$`)
)

func PublicOrigin(raw string) (string, bool) {
	if strings.ContainsFunc(raw, func(r rune) bool { return r >= utf8.RuneSelf }) {
		return "", false
	}
	m := originText.FindStringSubmatch(strings.ToLower(strings.TrimSuffix(raw, "/")))
	if m == nil {
		return "", false
	}
	scheme, host, port := m[1], m[2], m[3]
	if addressText.MatchString(host) {
		address, err := netip.ParseAddr(strings.Trim(host, "[]"))
		if err != nil || address.Is4In6() || address.Is6() != (host[0] == '[') {
			return "", false
		}
		if address.Is6() {
			host = "[" + address.String() + "]"
		}
	}
	if port == "" || port == map[string]string{"http": "80", "https": "443"}[scheme] {
		return scheme + "://" + host, true
	}
	_, err := strconv.ParseUint(port, 10, 16)
	return scheme + "://" + host + ":" + port, err == nil
}

func parsePrefixes(s string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, part := range strings.Split(s, ",") {
		if part = strings.TrimSpace(part); part == "" {
			continue
		}
		p, err := netip.ParsePrefix(part)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}

func positive(s string) (int, error) {
	n, err := strconv.Atoi(s)
	if err == nil && n < 1 {
		err = errors.New("must be at least 1")
	}
	return n, err
}
