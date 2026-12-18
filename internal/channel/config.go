package channel

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/samhvw8/termctl/internal/harness"
	"github.com/samhvw8/termctl/internal/term"
)

const defaultFlushInterval = 1500 * time.Millisecond

// RouteConfig configures declarative allowlist and routing in channels.toml.
type RouteConfig struct {
	Adapter      string   `toml:"adapter"`
	Channel      string   `toml:"channel"`
	TargetScope  string   `toml:"target_scope"`
	TargetPane   string   `toml:"target_pane"`
	AllowedUsers []string `toml:"allowed_users"`
	AllowedChats []string `toml:"allowed_chats"`
	AllowAll     bool     `toml:"allow_all"`
}

// PluginConfig configures one supervised stdio NDJSON channel plugin subprocess.
type PluginConfig struct {
	Name         string            `toml:"name"`
	Command      []string          `toml:"command"`
	Workdir      string            `toml:"workdir"`
	Env          map[string]string `toml:"env"`
	Enabled      *bool             `toml:"enabled"`
	Webhook      bool              `toml:"webhook"`
	TargetScope  string            `toml:"target_scope"`
	TargetPane   string            `toml:"target_pane"`
	AllowedUsers []string          `toml:"allowed_users"`
	AllowedChats []string          `toml:"allowed_chats"`
	AllowAll     bool              `toml:"allow_all"`
}

// IsEnabled reports whether the plugin should be started (defaults to true).
func (p PluginConfig) IsEnabled() bool {
	return p.Enabled == nil || *p.Enabled
}

// Policy converts plugin-level allowlist settings into a ChannelRoute fallback.
func (p PluginConfig) Policy() *harness.ChannelRoute {
	if !p.AllowAll && len(p.AllowedUsers) == 0 && len(p.AllowedChats) == 0 && p.TargetScope == "" && p.TargetPane == "" {
		return nil
	}
	return &harness.ChannelRoute{
		Adapter:      p.Name,
		TargetScope:  p.TargetScope,
		TargetPane:   p.TargetPane,
		AllowedUsers: append([]string(nil), p.AllowedUsers...),
		AllowedChats: append([]string(nil), p.AllowedChats...),
		AllowAll:     p.AllowAll,
	}
}

// Config is parsed from channels.toml (plus auto-discovered plugins when present).
type Config struct {
	DefaultTarget string         `toml:"default_target"`
	FlushInterval string         `toml:"flush_interval"`
	Routes        []RouteConfig  `toml:"routes"`
	Plugins       []PluginConfig `toml:"plugins"`
	BaseDir       string         `toml:"-"`
}

// DefaultConfigPath resolves $TERMCTL_CHANNELS_CONFIG else $XDG_CONFIG_HOME/termctl/channels.toml else ~/.config/termctl/channels.toml.
func DefaultConfigPath() string {
	if p := os.Getenv("TERMCTL_CHANNELS_CONFIG"); p != "" {
		return p
	}
	if x := os.Getenv("XDG_CONFIG_HOME"); x != "" {
		return filepath.Join(x, "termctl", "channels.toml")
	}
	return filepath.Join(harness.ExpandHome("~"), ".config", "termctl", "channels.toml")
}

// DefaultPluginDir returns the drop-in plugin folder beside channels.toml.
func DefaultPluginDir() string {
	return filepath.Join(filepath.Dir(DefaultConfigPath()), "channels")
}

// LoadConfig reads and validates a TOML channels config, returning an empty Config if missing.
func LoadConfig(path string) (*Config, error) {
	if path == "" {
		path = DefaultConfigPath()
	}
	cfg := &Config{BaseDir: filepath.Dir(path)}
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			cfg.discoverDropins(filepath.Join(cfg.BaseDir, "channels"))
			return cfg, nil
		}
		return nil, term.UsageErr("channels config %s: %v", path, err)
	}
	md, err := toml.Decode(string(raw), cfg)
	if err != nil {
		return nil, term.UsageErr("channels config %s: %v", path, err)
	}
	if und := md.Undecoded(); len(und) > 0 {
		return nil, term.UsageErr("channels config %s: unknown field %q", path, und[0].String())
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	cfg.discoverDropins(filepath.Join(cfg.BaseDir, "channels"))
	return cfg, nil
}

// Validate verifies FlushInterval and plugin definitions.
func (c *Config) Validate() error {
	if _, err := c.ParsedFlushInterval(); err != nil {
		return err
	}
	seen := make(map[string]bool, len(c.Plugins))
	for i, p := range c.Plugins {
		name := strings.TrimSpace(p.Name)
		if name == "" {
			return term.UsageErr("channels config: plugins[%d].name is required", i)
		}
		if seen[name] {
			return term.UsageErr("channels config: duplicate plugin name %q", name)
		}
		seen[name] = true
		if p.IsEnabled() && (len(p.Command) == 0 || strings.TrimSpace(p.Command[0]) == "") {
			return term.UsageErr("channels config: plugin %q requires a non-empty command", name)
		}
	}
	return nil
}

// ParsedFlushInterval parses FlushInterval or returns defaultFlushInterval.
func (c *Config) ParsedFlushInterval() (time.Duration, error) {
	if strings.TrimSpace(c.FlushInterval) == "" {
		return defaultFlushInterval, nil
	}
	d, err := time.ParseDuration(c.FlushInterval)
	if err != nil || d <= 0 || d > 60*time.Second {
		return 0, term.UsageErr("channels config: invalid flush_interval %q (want >0s and <=60s)", c.FlushInterval)
	}
	return d, nil
}

// HarnessRoutes merges [[routes]] and enabled plugin fallback policies into harness.ChannelRoute entries.
func (c *Config) HarnessRoutes() []harness.ChannelRoute {
	out := make([]harness.ChannelRoute, 0, len(c.Routes)+len(c.Plugins))
	for _, r := range c.Routes {
		out = append(out, harness.ChannelRoute{
			Adapter:      r.Adapter,
			ExternalChat: r.Channel,
			TargetScope:  r.TargetScope,
			TargetPane:   r.TargetPane,
			AllowedUsers: append([]string(nil), r.AllowedUsers...),
			AllowedChats: append([]string(nil), r.AllowedChats...),
			AllowAll:     r.AllowAll,
		})
	}
	for _, p := range c.Plugins {
		if pol := p.Policy(); pol != nil {
			out = append(out, *pol)
		}
	}
	return out
}

func (c *Config) discoverDropins(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	existing := make(map[string]bool, len(c.Plugins))
	for _, p := range c.Plugins {
		existing[p.Name] = true
	}
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		name := ent.Name()
		full := filepath.Join(dir, name)
		info, err := ent.Info()
		if err != nil {
			continue
		}
		var adapter string
		var cmd []string
		switch {
		case strings.HasPrefix(name, "termctl-chan-") && info.Mode()&0o111 != 0:
			adapter = strings.TrimPrefix(name, "termctl-chan-")
			cmd = []string{full}
		case strings.HasSuffix(name, ".ts") && !strings.HasSuffix(name, ".test.ts") && info.Mode()&0o111 != 0:
			adapter = strings.TrimSuffix(name, ".ts")
			adapter = strings.TrimPrefix(adapter, "chan-")
			cmd = []string{"bun", "run", full}
		default:
			continue
		}
		if adapter == "" || existing[adapter] {
			continue
		}
		existing[adapter] = true
		c.Plugins = append(c.Plugins, PluginConfig{
			Name:    adapter,
			Command: cmd,
			Webhook: true,
		})
	}
}

// ExpandString expands ${VAR} references using os.Getenv.
func ExpandString(s string) string {
	return os.ExpandEnv(strings.TrimSpace(s))
}

func (p PluginConfig) buildEnv(stateRoot string) []string {
	env := append([]string(nil), os.Environ()...)
	pluginState := filepath.Join(stateRoot, "plugins", p.Name)
	_ = os.MkdirAll(pluginState, 0o755)
	env = append(env,
		fmt.Sprintf("TERMCTL_PLUGIN_NAME=%s", p.Name),
		fmt.Sprintf("TERMCTL_STATE_DIR=%s", stateRoot),
		fmt.Sprintf("TERMCTL_PLUGIN_STATE_DIR=%s", pluginState),
	)
	for k, v := range p.Env {
		env = append(env, fmt.Sprintf("%s=%s", k, os.ExpandEnv(v)))
	}
	return env
}
