package cli

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/samhvw8/termctl/internal/harness"
	"github.com/samhvw8/termctl/internal/term"
	"github.com/samhvw8/termctl/internal/tui"
)

// A setting is one key of the user's termctl config: a file of "key = value" lines, read by termctl and
// harness-ops. An environment variable, then a flag, override it.
type setting struct {
	key, env, about string
	values          string
	options         []string
	allowCustom     bool
	normalize       func(string) string
	check           func(string) error
	defaultVal      func() (val, from string)
}

type harnessSettingSpec struct {
	key         string
	envSuffix   string
	values      string
	options     []string
	allowCustom bool
	about       string
	normalize   func(string) string
	check       func(string) error
	defaultVal  func(prof *harness.Profile) string
}

func normalizeOnOff(v string) string {
	if val, _, ok := harness.ParseOnOffBool(v); ok {
		return val
	}
	return strings.TrimSpace(v)
}

func checkOnOff(key string) func(string) error {
	return func(v string) error {
		if _, _, ok := harness.ParseOnOffBool(v); ok {
			return nil
		}
		return term.UsageErr("%s must be on or off (also accepts true/false/1/0), got %q", key, v)
	}
}

func normalizeInheritOnOff(v string) string {
	if strings.EqualFold(strings.TrimSpace(v), "inherit") {
		return "inherit"
	}
	return normalizeOnOff(v)
}

func checkInheritOnOff(key string) func(string) error {
	return func(v string) error {
		if strings.EqualFold(strings.TrimSpace(v), "inherit") {
			return nil
		}
		if _, _, ok := harness.ParseOnOffBool(v); ok {
			return nil
		}
		return term.UsageErr("%s must be inherit, on, or off (also accepts true/false/1/0), got %q", key, v)
	}
}

func normalizeBatchWindow(v string) string {
	s := strings.TrimSpace(v)
	switch strings.ToLower(s) {
	case "auto":
		return "auto"
	case "off":
		return "off"
	default:
		return s
	}
}

func normalizeHarnessBatchWindow(v string) string {
	s := strings.TrimSpace(v)
	if strings.EqualFold(s, "inherit") {
		return "inherit"
	}
	return normalizeBatchWindow(s)
}

var settings = []setting{
	{key: "spawn-backend", env: "TERMCTL_SPAWN_BACKEND",
		about:   "backend for new panes (spawn, task new, task review) when no --backend is given",
		values:  "iterm2 | tmux | hc | rex | ghostty",
		options: append([]string{}, term.BackendNames...),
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
		about:       "how long a parent pane's watcher holds notices to batch them (auto, 0s/off, or up to 60s)",
		values:      "auto | off | 0s..60s",
		options:     []string{"auto", "off", "2s", "5s"},
		allowCustom: true,
		normalize:   normalizeBatchWindow,
		check: func(v string) error {
			_, err := harness.ParseBatchWindow(v)
			return err
		},
		defaultVal: func() (string, string) {
			return "auto", "default"
		}},
	{key: "notify-cmd", env: "TERMCTL_NOTIFY_CMD",
		about:       "optional shell command run asynchronously when harness-ops ask creates a pending item",
		values:      "shell command (empty to unset)",
		allowCustom: true,
		check: func(string) error {
			return nil
		},
		defaultVal: func() (string, string) {
			return "", "unset"
		}},
	{key: "web-url", env: "TERMCTL_WEB_URL",
		about:       "optional base URL of the AFK web inbox (passed to notify-cmd as TERMCTL_WEB_URL)",
		values:      "http(s)://... (empty to unset)",
		allowCustom: true,
		check: func(v string) error {
			if v != "" && !strings.HasPrefix(v, "http://") && !strings.HasPrefix(v, "https://") {
				return term.UsageErr("web-url must start with http:// or https://")
			}
			return nil
		},
		defaultVal: func() (string, string) {
			return "", "unset"
		}},
	{key: "gc-archive-after", env: "TERMCTL_GC_ARCHIVE_AFTER",
		about:       "how long finished tasks and unbound scopes stay visible before state gc auto-archives them",
		values:      "duration (e.g. 24h, 7d, 2w, 1mo) | off",
		options:     []string{"off", "24h", "7d", "14d", "30d"},
		allowCustom: true,
		check: func(v string) error {
			_, err := harness.ParseRetentionDuration(v)
			return err
		},
		defaultVal: func() (string, string) {
			return "7d", "default"
		}},
	{key: "gc-purge-after", env: "TERMCTL_GC_PURGE_AFTER",
		about:       "how long archived jobs, dropped scopes, ended leases, done board items, and resolved asks stay before state gc purges them",
		values:      "duration (e.g. 7d, 30d, 90d) | off",
		options:     []string{"off", "7d", "30d", "90d"},
		allowCustom: true,
		check: func(v string) error {
			_, err := harness.ParseRetentionDuration(v)
			return err
		},
		defaultVal: func() (string, string) {
			return "30d", "default"
		}},
	{key: "auto-role", env: "TERMCTL_AUTO_ROLE",
		about:     "auto-promote caller pane to lead/coordinator/router when calling or spawning agents via harness-ops",
		values:    "on | off",
		options:   []string{"on", "off"},
		normalize: normalizeOnOff,
		check:     checkOnOff("auto-role"),
		defaultVal: func() (string, string) {
			return "on", "default"
		}},
}

var harnessSettings = []harnessSettingSpec{
	{
		key:       "msg-queue",
		envSuffix: "MSG_QUEUE",
		values:    "on | off",
		options:   []string{"on", "off"},
		about:     "auto-queue msg/send into watcher batch when target is watched (off sends straight to harness)",
		normalize: normalizeOnOff,
		check:     checkOnOff("msg-queue"),
		defaultVal: func(prof *harness.Profile) string {
			if prof != nil && !prof.MsgQueue {
				return "off"
			}
			return "on"
		},
	},
	{
		key:       "deliver-when-busy",
		envSuffix: "DELIVER_WHEN_BUSY",
		values:    "on | off",
		options:   []string{"on", "off"},
		about:     "deliver queued notices (task done, progress, report, channel) while harness is working (drafts and dialogs still block)",
		normalize: normalizeOnOff,
		check:     checkOnOff("deliver-when-busy"),
		defaultVal: func(prof *harness.Profile) string {
			if prof != nil && prof.DeliverWhenBusy {
				return "on"
			}
			return "off"
		},
	},
	{
		key:         "batch-window",
		envSuffix:   "BATCH_WINDOW",
		values:      "inherit | auto | off | 0s..60s",
		options:     []string{"inherit", "auto", "off", "2s", "5s"},
		allowCustom: true,
		about:       "watcher batch hold window for owners running this harness (inherit uses global batch-window)",
		normalize:   normalizeHarnessBatchWindow,
		check: func(v string) error {
			if strings.EqualFold(strings.TrimSpace(v), "inherit") {
				return nil
			}
			_, err := harness.ParseBatchWindow(v)
			return err
		},
		defaultVal: func(prof *harness.Profile) string {
			if prof != nil && prof.Spec != nil {
				if bw := strings.TrimSpace(prof.Spec.BatchWindow); bw != "" {
					return bw
				}
			}
			return "inherit"
		},
	},
}

func harnessEnvName(hName, suffix string) string {
	norm := strings.ToUpper(hName)
	norm = strings.ReplaceAll(norm, "-", "_")
	norm = strings.ReplaceAll(norm, ".", "_")
	return "TERMCTL_HARNESS_" + norm + "_" + suffix
}

func harnessSettingKeys() []string {
	out := make([]string, 0, len(harnessSettings))
	for _, hs := range harnessSettings {
		out = append(out, hs.key)
	}
	return out
}

func findHarnessSettingSpec(subKey string) (harnessSettingSpec, error) {
	for _, hs := range harnessSettings {
		if hs.key == subKey {
			return hs, nil
		}
	}
	return harnessSettingSpec{}, term.UsageErr("unknown harness config key %q. Known per-harness keys: %s", subKey, strings.Join(harnessSettingKeys(), ", "))
}

func parseHarnessKey(key string) (hName, subKey string, ok bool) {
	if !strings.HasPrefix(key, "harness.") {
		return "", "", false
	}
	rest := strings.TrimPrefix(key, "harness.")
	idx := strings.LastIndexByte(rest, '.')
	if idx <= 0 || idx == len(rest)-1 {
		return rest, "", true
	}
	return rest[:idx], rest[idx+1:], true
}

func makeHarnessSetting(hName string, prof *harness.Profile, hs harnessSettingSpec) setting {
	fullKey := "harness." + hName + "." + hs.key
	def := hs.defaultVal(prof)
	return setting{
		key:         fullKey,
		env:         harnessEnvName(hName, hs.envSuffix),
		about:       hs.about,
		values:      hs.values,
		options:     append([]string{}, hs.options...),
		allowCustom: hs.allowCustom,
		normalize:   hs.normalize,
		check:       hs.check,
		defaultVal: func() (string, string) {
			return def, "default: profile"
		},
	}
}

func findSetting(key string) (setting, error) {
	for _, s := range settings {
		if s.key == key {
			return s, nil
		}
	}
	if hName, subKey, ok := parseHarnessKey(key); ok {
		if subKey == "" {
			return setting{}, term.UsageErr("invalid harness config key %q (want harness.<name>.<key>; keys: %s)", key, strings.Join(harnessSettingKeys(), ", "))
		}
		prof, exists := harness.Profiles[hName]
		if !exists || prof == nil {
			return setting{}, term.UsageErr("unknown harness %q in config key %q. Known harnesses: %s", hName, key, strings.Join(harness.KnownProfileNames(), ", "))
		}
		hs, err := findHarnessSettingSpec(subKey)
		if err != nil {
			return setting{}, err
		}
		return makeHarnessSetting(hName, prof, hs), nil
	}
	if sDir, subKey, ok := harness.ParseSpaceKey(key); ok {
		if subKey == "" || (subKey != "auto-role" && subKey != "auto_role") {
			return setting{}, term.UsageErr("invalid space config key %q (want space.<dir>.auto-role)", key)
		}
		if strings.TrimSpace(sDir) == "" {
			return setting{}, term.UsageErr("invalid space config key %q: empty directory", key)
		}
		fullKey := "space." + harness.NormalizeSpaceDir(sDir) + ".auto-role"
		return setting{
			key:       fullKey,
			env:       "TERMCTL_AUTO_ROLE",
			about:     "per-space auto-role override for " + sDir + " (matches directory and subdirectories; longest prefix wins)",
			values:    "inherit | on | off",
			options:   []string{"inherit", "on", "off"},
			normalize: normalizeInheritOnOff,
			check:     checkInheritOnOff(fullKey),
			defaultVal: func() (string, string) {
				return "inherit", "default"
			},
		}, nil
	}
	if key == "auto_role" {
		return findSetting("auto-role")
	}
	var keys []string
	for _, s := range settings {
		keys = append(keys, s.key)
	}
	return setting{}, term.UsageErr("unknown config key '%s'. Known: %s (and harness.<name>.<key>, space.<dir>.auto-role)", key, strings.Join(keys, ", "))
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
	curSection := "global"
	curSpaceDir := ""
	sc := bufio.NewScanner(strings.NewReader(string(data)))
	for n := 1; sc.Scan(); n++ {
		line := harness.StripInlineComment(sc.Text())
		if line == "" {
			continue
		}
		if kind, sdir, ok := harness.ParseSpaceSectionHeader(line); ok {
			curSection = kind
			curSpaceDir = sdir
			continue
		}
		if curSection == "other" {
			continue
		}
		k, v, ok := harness.SplitKeyValue(line)
		if !ok || k == "" {
			return nil, term.UsageErr("config %s line %d: want key = value, got %q", path, n, line)
		}
		if curSection == "space" && curSpaceDir != "" {
			k = "space." + curSpaceDir + "." + k
		}
		s, err := findSetting(k)
		if err != nil {
			return nil, term.UsageErr("config %s line %d: %s", path, n, err.(*term.Error).Msg)
		}
		if err := s.check(v); err != nil {
			return nil, term.UsageErr("config %s line %d: %s", path, n, err.(*term.Error).Msg)
		}
		if s.normalize != nil {
			v = s.normalize(v)
		}
		vals[s.key] = v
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
		if s.normalize != nil {
			v = s.normalize(v)
		}
		return v, "env " + s.env, nil
	}
	path := configPath()
	vals, err := readConfig(path)
	if err != nil {
		return "", "", err
	}
	if v, ok := vals[s.key]; ok {
		return v, path, nil
	}
	return "", "", nil
}

func harnessDefaultGeneric(subKey string) string {
	switch subKey {
	case "msg-queue":
		return "on"
	case "deliver-when-busy":
		return "off"
	case "batch-window":
		return "inherit"
	default:
		return ""
	}
}

func harnessEffectiveValue(hName, subKey string) (val, from, defVal string, isOverride, isNonGenericDefault bool, err error) {
	prof, ok := harness.Profiles[hName]
	if !ok || prof == nil {
		return "", "", "", false, false, term.UsageErr("unknown harness %q. Known harnesses: %s", hName, strings.Join(harness.KnownProfileNames(), ", "))
	}
	hs, err := findHarnessSettingSpec(subKey)
	if err != nil {
		return "", "", "", false, false, err
	}
	defVal = hs.defaultVal(prof)
	isNonGenericDefault = defVal != harnessDefaultGeneric(subKey)
	v, src, err := configValue("harness." + hName + "." + subKey)
	if err != nil {
		return "", "", "", false, false, err
	}
	if src != "" {
		return v, src, defVal, true, isNonGenericDefault, nil
	}
	return defVal, "default: profile", defVal, false, isNonGenericDefault, nil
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

func (a *App) gcArchiveAfter() time.Duration {
	v, src, err := configValue("gc-archive-after")
	if err != nil || src == "" || strings.TrimSpace(v) == "" {
		return harness.DefaultGCArchiveAfter
	}
	d, err := harness.ParseRetentionDuration(v)
	if err != nil {
		return harness.DefaultGCArchiveAfter
	}
	return d
}

func (a *App) gcPurgeAfter() time.Duration {
	v, src, err := configValue("gc-purge-after")
	if err != nil || src == "" || strings.TrimSpace(v) == "" {
		return harness.DefaultGCPurgeAfter
	}
	d, err := harness.ParseRetentionDuration(v)
	if err != nil {
		return harness.DefaultGCPurgeAfter
	}
	return d
}

func harnessMsgQueueConfig(prof *harness.Profile) (bool, error) {
	if prof == nil {
		return true, nil
	}
	val, _, _, _, _, err := harnessEffectiveValue(prof.Name, "msg-queue")
	if err != nil {
		return false, err
	}
	return val == "on", nil
}

func harnessDeliverWhenBusyConfig(prof *harness.Profile) (bool, error) {
	if prof == nil {
		return false, nil
	}
	val, _, _, _, _, err := harnessEffectiveValue(prof.Name, "deliver-when-busy")
	if err != nil {
		return false, err
	}
	return val == "on", nil
}

func harnessBatchWindowConfig(prof *harness.Profile) (float64, error) {
	if prof == nil {
		return batchWindowConfig()
	}
	val, _, _, _, _, err := harnessEffectiveValue(prof.Name, "batch-window")
	if err != nil {
		return 0, err
	}
	if val == "" || strings.EqualFold(val, "inherit") {
		return batchWindowConfig()
	}
	return harness.ParseBatchWindow(val)
}

func batchWindowForHarnessName(name string) float64 {
	if prof, ok := harness.Profiles[name]; ok && prof != nil {
		if bw, err := harnessBatchWindowConfig(prof); err == nil {
			return bw
		}
	}
	if bw, err := batchWindowConfig(); err == nil {
		return bw
	}
	return harness.DefaultBatchWindow
}

func deliverWhenBusyForHarnessName(name string) bool {
	if prof, ok := harness.Profiles[name]; ok && prof != nil {
		if v, err := harnessDeliverWhenBusyConfig(prof); err == nil {
			return v
		}
		return prof.DeliverWhenBusy
	}
	return false
}

func anyBatchWindowEnabled() bool {
	if bw, err := batchWindowConfig(); err != nil || bw != 0 {
		return true
	}
	vals, err := readConfig(configPath())
	if err == nil {
		for k, v := range vals {
			if _, sub, ok := parseHarnessKey(k); ok && sub == "batch-window" && !strings.EqualFold(v, "inherit") {
				if bw, perr := harness.ParseBatchWindow(v); perr == nil && bw != 0 {
					return true
				}
			}
		}
	}
	for _, name := range harness.KnownProfileNames() {
		envName := harnessEnvName(name, "BATCH_WINDOW")
		if raw := os.Getenv(envName); raw != "" && !strings.EqualFold(strings.TrimSpace(raw), "inherit") {
			if bw, perr := harness.ParseBatchWindow(raw); perr == nil && bw != 0 {
				return true
			}
		}
		if p := harness.Profiles[name]; p != nil && p.BatchWindow != nil && *p.BatchWindow != 0 {
			return true
		}
	}
	return false
}

const configUsage = `usage: config [--json] [--all]            every global setting and active per-harness settings
       config keys [--json]               list all configurable keys, allowed values, and env vars
       config get KEY                     effective value (harness.<name>.<key> falls back to profile default)
       config set KEY VALUE               write a key to the config file
       config unset KEY                   remove a key from the config file
       config harness [NAME] [--json]     table of all harnesses, or all settings for NAME
       config harness NAME (get K | set K V | unset K)
       config space [DIR] [--json]        effective auto-role for DIR (default .) and saved space overrides
       config space [DIR] (get auto-role | set auto-role (on|off|inherit) [--local] | unset auto-role [--local])
       config edit [NAME]                 interactive TUI config editor (aliases: -i, interactive)`

type configEntryJSON struct {
	Key     string   `json:"key"`
	Value   string   `json:"value"`
	Default string   `json:"default"`
	Source  string   `json:"source"`
	Values  string   `json:"values"`
	Options []string `json:"options,omitempty"`
	Env     string   `json:"env"`
	About   string   `json:"about"`
}

// configCmd reads and writes the config file. It is the same command in termctl and harness-ops.
func (a *App) configCmd(rest []string) error {
	if len(rest) == 1 && (rest[0] == "-h" || rest[0] == "--help" || rest[0] == "help") {
		fmt.Fprintln(a.Out, configUsage)
		return nil
	}
	path := configPath()
	if len(rest) == 0 || strings.HasPrefix(rest[0], "-") {
		if len(rest) >= 1 && (rest[0] == "-i" || rest[0] == "--interactive") {
			if len(rest) > 2 {
				return term.UsageErr("%s", configUsage)
			}
			initial := ""
			if len(rest) == 2 {
				initial = rest[1]
			}
			return a.runConfigEdit(initial)
		}
		p, err := parseArgs(rest, []string{"--json", "--all"}, nil, -1)
		if err != nil {
			return err
		}
		if len(p.pos) != 0 {
			return term.UsageErr("%s", configUsage)
		}
		return a.printConfigList(path, p.bools["--json"], p.bools["--all"])
	}
	switch rest[0] {
	case "keys":
		p, err := parseArgs(rest[1:], []string{"--json"}, nil, -1)
		if err != nil {
			return err
		}
		if len(p.pos) != 0 {
			return term.UsageErr("usage: config keys [--json]")
		}
		return a.printConfigKeys(p.bools["--json"])
	case "harness":
		return a.configHarnessCmd(rest[1:])
	case "space":
		return a.configSpaceCmd(rest[1:])
	case "edit", "interactive":
		if len(rest) > 2 {
			return term.UsageErr("usage: config edit [NAME]")
		}
		initial := ""
		if len(rest) == 2 {
			initial = rest[1]
		}
		return a.runConfigEdit(initial)
	case "get":
		if len(rest) != 2 {
			return term.UsageErr("%s", configUsage)
		}
		if hName, subKey, ok := parseHarnessKey(rest[1]); ok && subKey != "" {
			v, _, _, _, _, err := harnessEffectiveValue(hName, subKey)
			if err != nil {
				return err
			}
			fmt.Fprintln(a.Out, v)
			return nil
		}
		if sDir, subKey, ok := harness.ParseSpaceKey(rest[1]); ok && (subKey == "auto-role" || subKey == "auto_role") {
			fmt.Fprintln(a.Out, harness.ResolveAutoRole(sDir, os.Getenv).Value)
			return nil
		}
		v, src, err := configValue(rest[1])
		if err != nil {
			return err
		}
		if src == "" && (rest[1] == "auto-role" || rest[1] == "auto_role") {
			v = "on"
		}
		fmt.Fprintln(a.Out, v)
		return nil
	case "set":
		if len(rest) != 3 {
			return term.UsageErr("%s", configUsage)
		}
		return a.configSetKey(path, rest[1], rest[2])
	case "unset":
		if len(rest) != 2 {
			return term.UsageErr("%s", configUsage)
		}
		return a.configUnsetKey(path, rest[1])
	}
	return term.UsageErr("%s", configUsage)
}

func (a *App) configSetKey(path, key, value string) error {
	s, err := findSetting(key)
	if err != nil {
		return err
	}
	if err := s.check(value); err != nil {
		return err
	}
	if s.normalize != nil {
		value = s.normalize(value)
	}
	if err := writeConfig(path, s.key, value, false); err != nil {
		return err
	}
	fmt.Fprintf(a.Out, "%s = %s  (%s)\n", s.key, value, path)
	if v := os.Getenv(s.env); v != "" {
		fmt.Fprintf(a.Err, "note: %s=%s is set in your environment and wins over the file\n", s.env, v)
	}
	return nil
}

func (a *App) configUnsetKey(path, key string) error {
	s, err := findSetting(key)
	if err != nil {
		return err
	}
	if err := writeConfig(path, s.key, "", true); err != nil {
		return err
	}
	fmt.Fprintf(a.Out, "unset %s  (%s)\n", s.key, path)
	return nil
}

func (a *App) printConfigList(path string, asJSON, showAll bool) error {
	var globals []configEntryJSON
	for _, s := range settings {
		v, from, err := configValue(s.key)
		if err != nil {
			return err
		}
		def, defFrom := "", ""
		if s.defaultVal != nil {
			def, defFrom = s.defaultVal()
		}
		if from == "" {
			v, from = def, defFrom
		}
		globals = append(globals, configEntryJSON{
			Key:     s.key,
			Value:   v,
			Default: def,
			Source:  from,
			Values:  s.values,
			Options: s.options,
			Env:     s.env,
			About:   s.about,
		})
	}
	harnesses := map[string][]configEntryJSON{}
	for _, hName := range harness.KnownProfileNames() {
		prof := harness.Profiles[hName]
		var rows []configEntryJSON
		for _, hs := range harnessSettings {
			val, src, defVal, isOvr, isNonGen, err := harnessEffectiveValue(hName, hs.key)
			if err != nil {
				return err
			}
			if !showAll && !isOvr && !isNonGen {
				continue
			}
			rows = append(rows, configEntryJSON{
				Key:     "harness." + hName + "." + hs.key,
				Value:   val,
				Default: defVal,
				Source:  src,
				Values:  hs.values,
				Options: hs.options,
				Env:     harnessEnvName(hName, hs.envSuffix),
				About:   hs.about,
			})
		}
		if len(rows) > 0 || (showAll && prof != nil) {
			harnesses[hName] = rows
		}
	}
	spaces := harness.ListSpaceAutoRoleEntries(path)
	if asJSON {
		out := map[string]any{
			"path":         path,
			"global":       globals,
			"harness_keys": harnessSettingKeys(),
			"harnesses":    harnesses,
			"spaces":       spaces,
		}
		data, _ := json.MarshalIndent(out, "", " ")
		fmt.Fprintln(a.Out, string(data))
		return nil
	}
	fmt.Fprintf(a.Out, "# %s\n", path)
	for _, g := range globals {
		fmt.Fprintf(a.Out, "%s = %s\t# %s; %s [values: %s]\n", g.Key, g.Value, g.Source, g.About, g.Values)
	}
	if len(spaces) > 0 {
		fmt.Fprintf(a.Out, "\n# per-space overrides (config space [DIR] for effective resolution)\n")
		for _, sp := range spaces {
			fmt.Fprintf(a.Out, "space.%s.auto-role = %s\t# %s\n", sp.NormDir, sp.Value, path)
		}
	}
	fmt.Fprintf(a.Out, "\n# per-harness settings (config harness [NAME] for all harnesses; config keys for full list; config edit for interactive)\n")
	printed := 0
	for _, hName := range harness.KnownProfileNames() {
		for _, r := range harnesses[hName] {
			fmt.Fprintf(a.Out, "%s = %s\t# %s; %s [values: %s]\n", r.Key, r.Value, r.Source, r.About, r.Values)
			printed++
		}
	}
	if printed == 0 {
		fmt.Fprintf(a.Out, "# (all harnesses use generic defaults; run config --all or config harness)\n")
	}
	return nil
}

func (a *App) printConfigKeys(asJSON bool) error {
	names := harness.KnownProfileNames()
	if asJSON {
		var globalKeys, harnessKeys []map[string]any
		for _, s := range settings {
			def := ""
			if s.defaultVal != nil {
				def, _ = s.defaultVal()
			}
			globalKeys = append(globalKeys, map[string]any{
				"key":     s.key,
				"values":  s.values,
				"default": def,
				"env":     s.env,
				"about":   s.about,
			})
		}
		for _, hs := range harnessSettings {
			harnessKeys = append(harnessKeys, map[string]any{
				"key":     "harness.<name>." + hs.key,
				"values":  hs.values,
				"default": harnessDefaultGeneric(hs.key) + " (profile may override)",
				"env":     "TERMCTL_HARNESS_<NAME>_" + hs.envSuffix,
				"about":   hs.about,
			})
		}
		spaceKeys := []map[string]any{
			{
				"key":     "space.<dir>.auto-role",
				"values":  "inherit | on | off",
				"default": "inherit",
				"env":     "TERMCTL_AUTO_ROLE",
				"local":   ".termctl.toml (auto_role = true|false)",
				"about":   "per-space auto-role override (matches directory and subdirectories; longest prefix wins)",
			},
		}
		data, _ := json.MarshalIndent(map[string]any{
			"global":    globalKeys,
			"harness":   harnessKeys,
			"space":     spaceKeys,
			"harnesses": names,
		}, "", " ")
		fmt.Fprintln(a.Out, string(data))
		return nil
	}
	fmt.Fprintln(a.Out, "GLOBAL KEYS:")
	for _, s := range settings {
		def := ""
		if s.defaultVal != nil {
			def, _ = s.defaultVal()
		}
		fmt.Fprintf(a.Out, "  %-28s  values: %-32s  default: %s\n", s.key, s.values, def)
		fmt.Fprintf(a.Out, "    %s (env: %s)\n", s.about, s.env)
	}
	fmt.Fprintln(a.Out, "\nPER-HARNESS KEYS:")
	for _, hs := range harnessSettings {
		fmt.Fprintf(a.Out, "  %-28s  values: %-32s  default: %s\n", "harness.<name>."+hs.key, hs.values, harnessDefaultGeneric(hs.key))
		fmt.Fprintf(a.Out, "    %s (env: TERMCTL_HARNESS_<NAME>_%s)\n", hs.about, hs.envSuffix)
	}
	fmt.Fprintln(a.Out, "\nPER-SPACE KEYS:")
	fmt.Fprintf(a.Out, "  %-28s  values: %-32s  default: %s\n", "space.<dir>.auto-role", "inherit | on | off", "inherit")
	fmt.Fprintf(a.Out, "    per-space auto-role override (env: TERMCTL_AUTO_ROLE; local file: .termctl.toml auto_role = true|false)\n")
	fmt.Fprintf(a.Out, "\nHARNESSES (%d): %s\n", len(names), strings.Join(names, ", "))
	return nil
}

func formatSourceBadge(src string) string {
	switch {
	case strings.HasPrefix(src, "env "):
		return " (env)"
	case src == "default: profile":
		return ""
	case src != "":
		return " (config)"
	default:
		return ""
	}
}

func (a *App) configHarnessCmd(rest []string) error {
	p, err := parseArgs(rest, []string{"--json"}, nil, -1)
	if err != nil {
		return err
	}
	asJSON := p.bools["--json"]
	names := harness.KnownProfileNames()
	if len(p.pos) == 0 {
		if asJSON {
			rows := make([]map[string]any, 0, len(names))
			for _, hName := range names {
				entry := map[string]any{"harness": hName}
				for _, hs := range harnessSettings {
					v, src, def, _, _, err := harnessEffectiveValue(hName, hs.key)
					if err != nil {
						return err
					}
					entry[hs.key] = map[string]string{"value": v, "default": def, "source": src}
				}
				rows = append(rows, entry)
			}
			data, _ := json.MarshalIndent(rows, "", " ")
			fmt.Fprintln(a.Out, string(data))
			return nil
		}
		fmt.Fprintf(a.Out, "%-14s %-16s %-20s %s\n", "HARNESS", "MSG-QUEUE", "DELIVER-WHEN-BUSY", "BATCH-WINDOW")
		for _, hName := range names {
			cols := make([]string, len(harnessSettings))
			for i, hs := range harnessSettings {
				v, src, _, isOvr, isNonGen, err := harnessEffectiveValue(hName, hs.key)
				if err != nil {
					return err
				}
				badge := formatSourceBadge(src)
				if !isOvr && isNonGen {
					badge = " (profile)"
				}
				cols[i] = v + badge
			}
			fmt.Fprintf(a.Out, "%-14s %-16s %-20s %s\n", hName, cols[0], cols[1], cols[2])
		}
		return nil
	}

	hName := p.pos[0]
	if _, ok := harness.Profiles[hName]; !ok {
		return term.UsageErr("unknown harness %q. Known harnesses: %s", hName, strings.Join(names, ", "))
	}
	if len(p.pos) == 1 {
		var rows []configEntryJSON
		for _, hs := range harnessSettings {
			v, src, def, _, _, err := harnessEffectiveValue(hName, hs.key)
			if err != nil {
				return err
			}
			rows = append(rows, configEntryJSON{
				Key:     "harness." + hName + "." + hs.key,
				Value:   v,
				Default: def,
				Source:  src,
				Values:  hs.values,
				Options: hs.options,
				Env:     harnessEnvName(hName, hs.envSuffix),
				About:   hs.about,
			})
		}
		if asJSON {
			data, _ := json.MarshalIndent(map[string]any{
				"harness":  hName,
				"path":     configPath(),
				"settings": rows,
			}, "", " ")
			fmt.Fprintln(a.Out, string(data))
			return nil
		}
		fmt.Fprintf(a.Out, "# harness %s (%s)\n", hName, configPath())
		for _, r := range rows {
			fmt.Fprintf(a.Out, "%s = %s\t# %s (default: %s); values: %s; env: %s\n", r.Key, r.Value, r.Source, r.Default, r.Values, r.Env)
			fmt.Fprintf(a.Out, "  # %s\n", r.About)
		}
		return nil
	}

	action := p.pos[1]
	path := configPath()
	switch action {
	case "get":
		if len(p.pos) != 3 {
			return term.UsageErr("usage: config harness %s get KEY", hName)
		}
		v, _, _, _, _, err := harnessEffectiveValue(hName, p.pos[2])
		if err != nil {
			return err
		}
		fmt.Fprintln(a.Out, v)
		return nil
	case "set":
		if len(p.pos) != 4 {
			return term.UsageErr("usage: config harness %s set KEY VALUE", hName)
		}
		return a.configSetKey(path, "harness."+hName+"."+p.pos[2], p.pos[3])
	case "unset":
		if len(p.pos) != 3 {
			return term.UsageErr("usage: config harness %s unset KEY", hName)
		}
		return a.configUnsetKey(path, "harness."+hName+"."+p.pos[2])
	default:
		return term.UsageErr("usage: config harness %s [get KEY | set KEY VALUE | unset KEY]", hName)
	}
}

type cliConfigProvider struct {
	path string
}

func (p cliConfigProvider) Path() string { return p.path }

func (p cliConfigProvider) Load() ([]tui.ConfigScope, error) {
	var scopes []tui.ConfigScope
	globalScope := tui.ConfigScope{Name: "global", Title: "global defaults"}
	for _, s := range settings {
		v, src, err := configValue(s.key)
		if err != nil {
			return nil, err
		}
		def, defFrom := "", ""
		if s.defaultVal != nil {
			def, defFrom = s.defaultVal()
		}
		if src == "" {
			v, src = def, defFrom
		} else {
			globalScope.Customized = true
		}
		globalScope.Items = append(globalScope.Items, tui.ConfigItem{
			FullKey:     s.key,
			ShortKey:    s.key,
			Value:       v,
			Default:     def,
			Source:      src,
			ValuesHint:  s.values,
			About:       s.about,
			Options:     append([]string{}, s.options...),
			AllowCustom: s.allowCustom,
			EnvVar:      s.env,
			EnvOverride: os.Getenv(s.env),
		})
	}
	scopes = append(scopes, globalScope)

	for _, hName := range harness.KnownProfileNames() {
		sc := tui.ConfigScope{Name: hName, Title: "harness." + hName}
		for _, hs := range harnessSettings {
			v, src, def, isOvr, isNonGen, err := harnessEffectiveValue(hName, hs.key)
			if err != nil {
				return nil, err
			}
			if isOvr || isNonGen {
				sc.Customized = true
			}
			envVar := harnessEnvName(hName, hs.envSuffix)
			sc.Items = append(sc.Items, tui.ConfigItem{
				FullKey:     "harness." + hName + "." + hs.key,
				ShortKey:    hs.key,
				Value:       v,
				Default:     def,
				Source:      src,
				ValuesHint:  hs.values,
				About:       hs.about,
				Options:     append([]string{}, hs.options...),
				AllowCustom: hs.allowCustom,
				EnvVar:      envVar,
				EnvOverride: os.Getenv(envVar),
			})
		}
		scopes = append(scopes, sc)
	}
	return scopes, nil
}

func (p cliConfigProvider) Set(fullKey, value string) (string, error) {
	s, err := findSetting(fullKey)
	if err != nil {
		return "", err
	}
	if err := s.check(value); err != nil {
		return "", err
	}
	if s.normalize != nil {
		value = s.normalize(value)
	}
	if err := writeConfig(p.path, s.key, value, false); err != nil {
		return "", err
	}
	if v := os.Getenv(s.env); v != "" {
		return fmt.Sprintf("env %s=%s overrides file", s.env, v), nil
	}
	return "", nil
}

func (p cliConfigProvider) Unset(fullKey string) error {
	s, err := findSetting(fullKey)
	if err != nil {
		return err
	}
	return writeConfig(p.path, s.key, "", true)
}

func (a *App) configSpaceCmd(rest []string) error {
	p, err := parseArgs(rest, []string{"--json", "--local"}, nil, -1)
	if err != nil {
		return err
	}
	asJSON := p.bools["--json"]
	local := p.bools["--local"]
	subcmds := map[string]bool{"get": true, "set": true, "unset": true}
	dir := "."
	action := ""
	var args []string
	switch {
	case len(p.pos) == 0:
		// show effective for "." + saved list
	case len(p.pos) >= 2 && subcmds[p.pos[1]]:
		dir = p.pos[0]
		action = p.pos[1]
		args = p.pos[2:]
	case subcmds[p.pos[0]]:
		action = p.pos[0]
		args = p.pos[1:]
	case len(p.pos) == 1:
		dir = p.pos[0]
	default:
		return term.UsageErr("usage: config space [DIR] [--json] | config space [DIR] (get auto-role | set auto-role (on|off|inherit) [--local] | unset auto-role [--local])")
	}
	normDir := harness.NormalizeSpaceDir(dir)
	cfgPath := configPath()

	if action == "" {
		if local {
			return term.UsageErr("--local applies only to set and unset")
		}
		res := harness.ResolveAutoRole(normDir, os.Getenv)
		spaces := harness.ListSpaceAutoRoleEntries(cfgPath)
		if asJSON {
			data, _ := json.MarshalIndent(map[string]any{
				"dir":       normDir,
				"auto_role": res,
				"spaces":    spaces,
			}, "", " ")
			fmt.Fprintln(a.Out, string(data))
			return nil
		}
		fmt.Fprintf(a.Out, "space = %s\nauto-role = %s\t# %s\n", normDir, res.Value, res.Source)
		if len(spaces) > 0 {
			fmt.Fprintf(a.Out, "\n# saved per-space overrides (%s)\n", cfgPath)
			for _, sp := range spaces {
				fmt.Fprintf(a.Out, "space.%s.auto-role = %s\n", sp.NormDir, sp.Value)
			}
		}
		return nil
	}

	switch action {
	case "get":
		if local {
			return term.UsageErr("--local applies only to set and unset")
		}
		if len(args) != 1 || (args[0] != "auto-role" && args[0] != "auto_role") {
			return term.UsageErr("usage: config space [DIR] get auto-role")
		}
		res := harness.ResolveAutoRole(normDir, os.Getenv)
		if asJSON {
			return json.NewEncoder(a.Out).Encode(res)
		}
		fmt.Fprintln(a.Out, res.Value)
		return nil
	case "set":
		if asJSON {
			return term.UsageErr("--json is not supported with config space set")
		}
		if len(args) != 2 || (args[0] != "auto-role" && args[0] != "auto_role") {
			return term.UsageErr("usage: config space [DIR] set auto-role (on|off|inherit) [--local]")
		}
		rawVal := args[1]
		if local {
			if strings.EqualFold(strings.TrimSpace(rawVal), "inherit") {
				tomlPath, err := harness.WriteLocalAutoRoleTOML(normDir, "", true)
				if err != nil {
					return err
				}
				fmt.Fprintf(a.Out, "unset auto_role  (%s)\n", tomlPath)
				return nil
			}
			val, _, ok := harness.ParseOnOffBool(rawVal)
			if !ok {
				return term.UsageErr("auto-role must be on, off, or inherit (also accepts true/false/1/0), got %q", rawVal)
			}
			tomlPath, err := harness.WriteLocalAutoRoleTOML(normDir, val, false)
			if err != nil {
				return err
			}
			fmt.Fprintf(a.Out, "auto_role = %s  (%s)\n", map[string]string{"on": "true", "off": "false"}[val], tomlPath)
			if v := os.Getenv("TERMCTL_AUTO_ROLE"); v != "" {
				fmt.Fprintf(a.Err, "note: TERMCTL_AUTO_ROLE=%s is set in your environment and wins over the file\n", v)
			}
			return nil
		}
		if strings.EqualFold(strings.TrimSpace(rawVal), "inherit") {
			if _, err := harness.SetSpaceAutoRole(cfgPath, normDir, "inherit", os.Getenv); err != nil {
				return err
			}
			fmt.Fprintf(a.Out, "unset space.%s.auto-role  (%s)\n", normDir, cfgPath)
			return nil
		}
		res, err := harness.SetSpaceAutoRole(cfgPath, normDir, rawVal, os.Getenv)
		if err != nil {
			return err
		}
		fmt.Fprintf(a.Out, "space.%s.auto-role = %s  (%s)\n", normDir, res.Value, cfgPath)
		if v := os.Getenv("TERMCTL_AUTO_ROLE"); v != "" {
			fmt.Fprintf(a.Err, "note: TERMCTL_AUTO_ROLE=%s is set in your environment and wins over the file\n", v)
		}
		return nil
	case "unset":
		if asJSON {
			return term.UsageErr("--json is not supported with config space unset")
		}
		if len(args) != 1 || (args[0] != "auto-role" && args[0] != "auto_role") {
			return term.UsageErr("usage: config space [DIR] unset auto-role [--local]")
		}
		if local {
			tomlPath, err := harness.WriteLocalAutoRoleTOML(normDir, "", true)
			if err != nil {
				return err
			}
			fmt.Fprintf(a.Out, "unset auto_role  (%s)\n", tomlPath)
			return nil
		}
		if _, err := harness.SetSpaceAutoRole(cfgPath, normDir, "inherit", os.Getenv); err != nil {
			return err
		}
		fmt.Fprintf(a.Out, "unset space.%s.auto-role  (%s)\n", normDir, cfgPath)
		return nil
	default:
		return term.UsageErr("unknown config space action %q", action)
	}
}

func (a *App) runConfigEdit(initialScope string) error {
	if initialScope != "" && initialScope != "global" {
		if _, ok := harness.Profiles[initialScope]; !ok {
			return term.UsageErr("unknown harness %q (known: global, %s)", initialScope, strings.Join(harness.KnownProfileNames(), ", "))
		}
	}
	return tui.RunConfig(cliConfigProvider{path: configPath()}, initialScope)
}

// writeConfig sets or removes one key and keeps every other line, comments included.
// Handles flat keys, [space."<dir>"] sections, key normalization, empty-section cleanup,
// mode preservation, and atomic temp-file writes.
func writeConfig(path, key, value string, remove bool) error {
	if _, err := readConfig(path); err != nil {
		return err // never rewrite a file it cannot read
	}
	targetKey := key
	if ts, err := findSetting(key); err == nil {
		targetKey = ts.key
	}
	mode := os.FileMode(0o644)
	if fi, serr := os.Stat(path); serr == nil {
		mode = fi.Mode().Perm()
	}
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return term.BackendErr("config %s: %v", path, err)
	}
	type block struct {
		headerKind string // "global", "space", "other"
		headerLine string
		lines      []string
	}
	var blocks []block
	cur := block{headerKind: "global"}
	curSpaceDir := ""
	done := false
	rawLines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	if len(data) == 0 {
		rawLines = nil
	}
	for _, line := range rawLines {
		trimmed := harness.StripInlineComment(line)
		if kind, sdir, isHdr := harness.ParseSpaceSectionHeader(trimmed); isHdr {
			blocks = append(blocks, cur)
			cur = block{headerKind: kind, headerLine: line}
			curSpaceDir = sdir
			continue
		}
		if cur.headerKind != "other" && trimmed != "" {
			if k, _, ok := harness.SplitKeyValue(trimmed); ok {
				lookupKey := k
				if cur.headerKind == "space" && curSpaceDir != "" {
					lookupKey = "space." + curSpaceDir + "." + k
				}
				if s, serr := findSetting(lookupKey); serr == nil && s.key == targetKey {
					if !remove && !done {
						if cur.headerKind == "space" {
							cur.lines = append(cur.lines, "auto-role = "+value)
						} else {
							cur.lines = append(cur.lines, formatConfigEntry(targetKey, value))
						}
					}
					done = true
					continue
				}
			}
		}
		cur.lines = append(cur.lines, line)
	}
	blocks = append(blocks, cur)

	// Remove empty [space."..."] sections whose last key was removed.
	var out []string
	firstHeaderEmitted := false
	appendNew := func() {
		if remove || done {
			return
		}
		if sDir, sub, ok := harness.ParseSpaceKey(targetKey); ok && sub == "auto-role" && strings.ContainsAny(sDir, "=#\"'") {
			// Append as a dedicated [space."..."] section at the end.
			return
		}
		out = append(out, formatConfigEntry(targetKey, value))
		done = true
	}
	for i, b := range blocks {
		if b.headerKind == "space" {
			hasContent := false
			for _, ln := range b.lines {
				if strings.TrimSpace(ln) != "" {
					hasContent = true
					break
				}
			}
			if !hasContent {
				continue
			}
		}
		if i > 0 {
			if !firstHeaderEmitted {
				appendNew()
				firstHeaderEmitted = true
			}
			out = append(out, b.headerLine)
		}
		out = append(out, b.lines...)
	}
	if !remove && !done {
		if sDir, sub, ok := harness.ParseSpaceKey(targetKey); ok && sub == "auto-role" && strings.ContainsAny(sDir, "=#\"'") {
			out = append(out, fmt.Sprintf("[space.%q]", sDir), "auto-role = "+value)
		} else {
			out = append(out, formatConfigEntry(targetKey, value))
		}
	}
	// Trim leading blank lines left by removed entries.
	for len(out) > 0 && strings.TrimSpace(out[0]) == "" {
		out = out[1:]
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return term.BackendErr("config %s: %v", path, err)
	}
	body := strings.Join(out, "\n")
	if body != "" {
		body += "\n"
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".config-*.tmp")
	if err != nil {
		return term.BackendErr("config %s: %v", path, err)
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write([]byte(body)); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return term.BackendErr("config %s: %v", path, err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return term.BackendErr("config %s: %v", path, err)
	}
	if err := os.Chmod(tmpName, mode); err != nil {
		os.Remove(tmpName)
		return term.BackendErr("config %s: %v", path, err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		os.Remove(tmpName)
		return term.BackendErr("config %s: %v", path, err)
	}
	return nil
}

func formatConfigEntry(key, value string) string {
	return key + " = " + value
}
