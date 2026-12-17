package cli

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/samhvw8/termctl/internal/harness"
	"github.com/samhvw8/termctl/internal/term"
)

// A setting is one key of the user's termctl config: a file of "key = value" lines, read by termctl and
// harness-ops. An environment variable, then a flag, override it.
type setting struct {
	key, env, about string
	check           func(string) error
	defaultVal      func() (val, from string)
}

var settings = []setting{
	{key: "spawn-backend", env: "TERMCTL_SPAWN_BACKEND",
		about: "backend for new panes (spawn, task new, task review) when no --backend is given",
		check: func(v string) error {
			if !term.IsBackend(v) {
				return term.UsageErr("spawn-backend: unknown backend '%s'. Known: %s", v, strings.Join(term.BackendNames, ", "))
			}
			return nil
		},
		defaultVal: func() (string, string) {
			v := term.DetectEnv()
			if v == "" {
				v = "(none detected)"
			}
			return v, "default: the terminal you run in"
		}},
	{key: "batch-window", env: "TERMCTL_BATCH_WINDOW",
		about: "how long a parent pane's watcher holds notices to batch them (auto, 0s/off, or up to 60s)",
		check: func(v string) error {
			_, err := harness.ParseBatchWindow(v)
			return err
		},
		defaultVal: func() (string, string) {
			return "auto", "default"
		}},
	{key: "notify-cmd", env: "TERMCTL_NOTIFY_CMD",
		about: "optional shell command run asynchronously when harness-ops ask creates a pending item",
		check: func(string) error {
			return nil
		},
		defaultVal: func() (string, string) {
			return "", "unset"
		}},
	{key: "web-url", env: "TERMCTL_WEB_URL",
		about: "optional base URL of the AFK web inbox (passed to notify-cmd as TERMCTL_WEB_URL)",
		check: func(v string) error {
			if v != "" && !strings.HasPrefix(v, "http://") && !strings.HasPrefix(v, "https://") {
				return term.UsageErr("web-url must start with http:// or https://")
			}
			return nil
		},
		defaultVal: func() (string, string) {
			return "", "unset"
		}},
}

func findSetting(key string) (setting, error) {
	for _, s := range settings {
		if s.key == key {
			return s, nil
		}
	}
	var keys []string
	for _, s := range settings {
		keys = append(keys, s.key)
	}
	return setting{}, term.UsageErr("unknown config key '%s'. Known: %s", key, strings.Join(keys, ", "))
}

// configPath is $TERMCTL_CONFIG, else $XDG_CONFIG_HOME/termctl/config, else ~/.config/termctl/config.
func configPath() string {
	if f := os.Getenv("TERMCTL_CONFIG"); f != "" {
		return f
	}
	if x := os.Getenv("XDG_CONFIG_HOME"); x != "" {
		return filepath.Join(x, "termctl", "config")
	}
	return filepath.Join(harness.ExpandHome("~"), ".config", "termctl", "config")
}

// readConfig parses the config file; a missing file is empty. A line that is not "key = value", or a key
// or value it does not know, is an error naming the line: a typo must not quietly change where panes open.
func readConfig(path string) (map[string]string, error) {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, term.UsageErr("config %s: %v", path, err)
	}
	vals := map[string]string{}
	sc := bufio.NewScanner(strings.NewReader(string(data)))
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		k, v = strings.TrimSpace(k), strings.Trim(strings.TrimSpace(v), "\"'")
		if !ok || k == "" {
			return nil, term.UsageErr("config %s line %d: want key = value, got %q", path, n, line)
		}
		s, err := findSetting(k)
		if err != nil {
			return nil, term.UsageErr("config %s line %d: %s", path, n, err.(*term.Error).Msg)
		}
		if err := s.check(v); err != nil {
			return nil, term.UsageErr("config %s line %d: %s", path, n, err.(*term.Error).Msg)
		}
		vals[k] = v
	}
	return vals, nil
}

// configValue is a setting's value and where it came from ("env NAME", the file path, or "" when unset).
func configValue(key string) (string, string, error) {
	s, err := findSetting(key)
	if err != nil {
		return "", "", err
	}
	if v := os.Getenv(s.env); v != "" {
		if err := s.check(v); err != nil {
			return "", "", term.UsageErr("%s: %s", s.env, err.(*term.Error).Msg)
		}
		return v, "env " + s.env, nil
	}
	path := configPath()
	vals, err := readConfig(path)
	if err != nil {
		return "", "", err
	}
	if v, ok := vals[key]; ok {
		return v, path, nil
	}
	return "", "", nil
}

// spawnOptions is o for a command that opens a new pane: --backend wins, then spawn-backend.
func spawnOptions(o *Options) (*Options, error) {
	if o.Backend != "" {
		return o, nil
	}
	v, _, err := configValue("spawn-backend")
	if err != nil || v == "" {
		return o, err
	}
	n := *o
	n.Backend = v
	return &n, nil
}

// batchWindowConfig returns the configured batch window in seconds, defaulting to harness.DefaultBatchWindow.
func batchWindowConfig() (float64, error) {
	v, _, err := configValue("batch-window")
	if err != nil {
		return 0, err
	}
	if v == "" {
		return harness.DefaultBatchWindow, nil
	}
	return harness.ParseBatchWindow(v)
}

const configUsage = `usage: config                    every setting, its value and where it comes from
       config get KEY
       config set KEY VALUE      write it to the config file
       config unset KEY`

// configCmd reads and writes the config file. It is the same command in termctl and harness-ops.
func (a *App) configCmd(rest []string) error {
	path := configPath()
	if len(rest) == 0 {
		fmt.Fprintf(a.Out, "# %s\n", path)
		for _, s := range settings {
			v, from, err := configValue(s.key)
			if err != nil {
				return err
			}
			if from == "" && s.defaultVal != nil {
				v, from = s.defaultVal()
			}
			fmt.Fprintf(a.Out, "%s = %s\t# %s; %s\n", s.key, v, from, s.about)
		}
		return nil
	}
	switch {
	case rest[0] == "get" && len(rest) == 2:
		v, _, err := configValue(rest[1])
		if err != nil {
			return err
		}
		fmt.Fprintln(a.Out, v)
		return nil
	case rest[0] == "set" && len(rest) == 3:
		s, err := findSetting(rest[1])
		if err != nil {
			return err
		}
		if err := s.check(rest[2]); err != nil {
			return err
		}
		if err := writeConfig(path, s.key, rest[2], false); err != nil {
			return err
		}
		fmt.Fprintf(a.Out, "%s = %s  (%s)\n", s.key, rest[2], path)
		if v := os.Getenv(s.env); v != "" {
			fmt.Fprintf(a.Err, "note: %s=%s is set in your environment and wins over the file\n", s.env, v)
		}
		return nil
	case rest[0] == "unset" && len(rest) == 2:
		s, err := findSetting(rest[1])
		if err != nil {
			return err
		}
		if err := writeConfig(path, s.key, "", true); err != nil {
			return err
		}
		fmt.Fprintf(a.Out, "unset %s  (%s)\n", s.key, path)
		return nil
	}
	return term.UsageErr("%s", configUsage)
}

// writeConfig sets or removes one key and keeps every other line, comments included.
func writeConfig(path, key, value string, remove bool) error {
	if _, err := readConfig(path); err != nil {
		return err // never rewrite a file it cannot read
	}
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return term.BackendErr("config %s: %v", path, err)
	}
	var out []string
	done := false
	for _, line := range strings.Split(strings.TrimRight(string(data), "\n"), "\n") {
		k, _, ok := strings.Cut(line, "=")
		if ok && !strings.HasPrefix(strings.TrimSpace(line), "#") && strings.TrimSpace(k) == key {
			if !remove && !done {
				out = append(out, key+" = "+value)
			}
			done = true
			continue
		}
		if line != "" || len(out) > 0 {
			out = append(out, line)
		}
	}
	if !remove && !done {
		out = append(out, key+" = "+value)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return term.BackendErr("config %s: %v", path, err)
	}
	body := strings.Join(out, "\n")
	if body != "" {
		body += "\n"
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(body), 0o644); err != nil {
		return term.BackendErr("config %s: %v", path, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		return term.BackendErr("config %s: %v", path, err)
	}
	return nil
}
