package cli

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	herdrmod "github.com/samhvw8/termctl/herdr-mod"
	"github.com/samhvw8/termctl/internal/harness"
	"github.com/samhvw8/termctl/internal/term"
)

const herdrModUsage = `usage: harness-ops herdr-mod <install|status> [--dir PATH]

  install [--dir PATH]   install the termctl-inbox GPUI mod into ~/.config/herdr-app/mods/termctl-inbox
  status [--dir PATH]    show whether the mod is installed`

func defaultHerdrModDir() string {
	base := os.Getenv("HERDR_APP_HOME")
	if base == "" {
		base = filepath.Join(harness.ExpandHome("~"), ".config", "herdr-app")
	}
	return filepath.Join(base, "mods", "termctl-inbox")
}

func (a *App) herdrModCmd(rest []string, o *Options) error {
	if len(rest) == 0 {
		return term.UsageErr("%s", herdrModUsage)
	}
	cmd, rest := rest[0], rest[1:]
	switch cmd {
	case "-h", "--help", "help":
		fmt.Fprintln(a.Out, herdrModUsage)
		return nil
	case "install":
		p, err := parseArgs(rest, nil, []string{"--dir"}, -1)
		if err != nil {
			return err
		}
		if err := applyOptions(p, o); err != nil {
			return err
		}
		dir := defaultHerdrModDir()
		if v := p.vals["--dir"]; v != "" {
			dir = harness.ExpandHome(v)
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return term.BackendErr("herdr-mod install: %v", err)
		}
		entries, err := fs.ReadDir(herdrmod.TermctlInboxFS, "termctl-inbox")
		if err != nil {
			return term.BackendErr("herdr-mod install: %v", err)
		}
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			raw, err := fs.ReadFile(herdrmod.TermctlInboxFS, "termctl-inbox/"+e.Name())
			if err != nil {
				return term.BackendErr("herdr-mod install: %v", err)
			}
			if err := os.WriteFile(filepath.Join(dir, e.Name()), raw, 0o644); err != nil {
				return term.BackendErr("herdr-mod install: %v", err)
			}
		}
		fmt.Fprintf(a.Out, "installed termctl-inbox mod to %s\n", dir)
		return nil
	case "status":
		p, err := parseArgs(rest, nil, []string{"--dir"}, -1)
		if err != nil {
			return err
		}
		if err := applyOptions(p, o); err != nil {
			return err
		}
		dir := defaultHerdrModDir()
		if v := p.vals["--dir"]; v != "" {
			dir = harness.ExpandHome(v)
		}
		_, mainErr := os.Stat(filepath.Join(dir, "main.js"))
		_, modErr := os.Stat(filepath.Join(dir, "mod.json"))
		if mainErr == nil && modErr == nil {
			fmt.Fprintf(a.Out, "installed: %s\n", dir)
			return nil
		}
		fmt.Fprintf(a.Out, "not installed: %s\n", dir)
		return nil
	default:
		return term.UsageErr("unknown herdr-mod command %q\n%s", cmd, herdrModUsage)
	}
}
