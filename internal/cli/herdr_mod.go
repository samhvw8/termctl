package cli

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	herdrmod "github.com/samhvw8/termctl/herdr-mod"
	"github.com/samhvw8/termctl/internal/harness"
	"github.com/samhvw8/termctl/internal/term"
	"github.com/samhvw8/termctl/internal/web"
)

const herdrModUsage = `usage: harness-ops herdr-mod <install|layout|status> [options]

  install [--only inbox|pane] [--dir PATH] [--layout] [--layout-name NAME] [--from main] [--layouts-dir PATH] [--width 360] [--force] [--switch]
                                              install termctl-inbox and termctl-pane mods (and optionally generate a personal Herdr layout)
  layout [--name termctl] [--from main] [--layouts-dir PATH] [--width 360] [--force] [--dry-run] [--switch]
                                              derive a personal Herdr layout from main.json with termctl-pane headers and termctl-inbox docked right
  status [--dir PATH] [--layouts-dir PATH] [--layout-name termctl] [--from main]
                                              show mod install state, layout drift status, and local SSE server status`

func defaultHerdrModsRoot() string {
	base := os.Getenv("HERDR_APP_HOME")
	if base == "" {
		base = filepath.Join(harness.ExpandHome("~"), ".config", "herdr-app")
	}
	return filepath.Join(base, "mods")
}

type embeddedMod struct {
	name     string
	fsys     fs.FS
	required []string
}

func herdrMods(only string) ([]embeddedMod, error) {
	all := []embeddedMod{
		{name: "termctl-inbox", fsys: herdrmod.TermctlInboxFS, required: []string{"main.js", "sse.js", "helpers.js", "arrange.js", "role_dialog.js", "move_space.js", "regroup.js", "views_shared.js", "views_workspaces.js", "mod.json"}},
		{name: "termctl-pane", fsys: herdrmod.TermctlPaneFS, required: []string{"main.js", "mod.json"}},
	}
	if only == "" {
		return all, nil
	}
	switch only {
	case "inbox", "termctl-inbox":
		return all[:1], nil
	case "pane", "termctl-pane":
		return all[1:], nil
	default:
		return nil, term.UsageErr("invalid --only %q (want inbox or pane)", only)
	}
}

func installModDir(dir string, mod embeddedMod) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return term.BackendErr("herdr-mod install: %v", err)
	}
	entries, err := fs.ReadDir(mod.fsys, mod.name)
	if err != nil {
		return term.BackendErr("herdr-mod install: %v", err)
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		raw, err := fs.ReadFile(mod.fsys, mod.name+"/"+e.Name())
		if err != nil {
			return term.BackendErr("herdr-mod install: %v", err)
		}
		if err := os.WriteFile(filepath.Join(dir, e.Name()), raw, 0o644); err != nil {
			return term.BackendErr("herdr-mod install: %v", err)
		}
	}
	return nil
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
		p, err := parseArgs(rest, []string{"--layout", "--force", "--switch"}, []string{"--dir", "--only", "--layout-name", "--from", "--layouts-dir", "--width"}, -1)
		if err != nil {
			return err
		}
		if err := applyOptions(p, o); err != nil {
			return err
		}
		mods, err := herdrMods(p.vals["--only"])
		if err != nil {
			return err
		}
		if v := p.vals["--dir"]; v != "" {
			dir := harness.ExpandHome(v)
			// Backward-compat: when --only targets one mod and --dir points straight at its folder, install there.
			if len(mods) == 1 && filepath.Base(dir) == mods[0].name {
				if err := installModDir(dir, mods[0]); err != nil {
					return err
				}
				fmt.Fprintf(a.Out, "installed %s mod to %s\n", mods[0].name, dir)
			} else {
				for _, m := range mods {
					dst := filepath.Join(dir, m.name)
					if err := installModDir(dst, m); err != nil {
						return err
					}
					fmt.Fprintf(a.Out, "installed %s mod to %s\n", m.name, dst)
				}
			}
		} else {
			root := defaultHerdrModsRoot()
			for _, m := range mods {
				dst := filepath.Join(root, m.name)
				if err := installModDir(dst, m); err != nil {
					return err
				}
				fmt.Fprintf(a.Out, "installed %s mod to %s\n", m.name, dst)
			}
		}
		if p.bools["--layout"] {
			width, err := p.int("--width", defaultHerdrInboxWidth)
			if err != nil {
				return err
			}
			if err := installHerdrLayout(a.Out, herdrLayoutOpts{
				Name:       p.vals["--layout-name"],
				From:       p.vals["--from"],
				LayoutsDir: p.vals["--layouts-dir"],
				Width:      width,
				Force:      p.bools["--force"],
				Switch:     p.bools["--switch"],
			}); err != nil {
				return err
			}
		}
		return nil

	case "layout":
		p, err := parseArgs(rest, []string{"--force", "--dry-run", "--switch"}, []string{"--name", "--from", "--layouts-dir", "--width"}, -1)
		if err != nil {
			return err
		}
		if err := applyOptions(p, o); err != nil {
			return err
		}
		width, err := p.int("--width", defaultHerdrInboxWidth)
		if err != nil {
			return err
		}
		return installHerdrLayout(a.Out, herdrLayoutOpts{
			Name:       p.vals["--name"],
			From:       p.vals["--from"],
			LayoutsDir: p.vals["--layouts-dir"],
			Width:      width,
			Force:      p.bools["--force"],
			DryRun:     p.bools["--dry-run"],
			Switch:     p.bools["--switch"],
		})

	case "status":
		p, err := parseArgs(rest, nil, []string{"--dir", "--layouts-dir", "--layout-name", "--from"}, -1)
		if err != nil {
			return err
		}
		if err := applyOptions(p, o); err != nil {
			return err
		}
		root := defaultHerdrModsRoot()
		if v := p.vals["--dir"]; v != "" {
			root = harness.ExpandHome(v)
		}
		mods, _ := herdrMods("")
		for _, m := range mods {
			dir := filepath.Join(root, m.name)
			ok := true
			for _, f := range m.required {
				if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
					ok = false
					break
				}
			}
			if ok {
				fmt.Fprintf(a.Out, "%s: installed (%s)\n", m.name, dir)
			} else {
				fmt.Fprintf(a.Out, "%s: not installed (%s)\n", m.name, dir)
			}
		}
		fmt.Fprintln(a.Out, describeHerdrLayoutStatus(p.vals["--layouts-dir"], p.vals["--layout-name"], p.vals["--from"]))
		if info, err := web.ReadServeInfo(harness.DefaultRoot()); err == nil && web.CheckHealth(info, 400*time.Millisecond) {
			fmt.Fprintf(a.Out, "sse server: running %s (pid %d)\n", info.URL, info.PID)
		} else {
			fmt.Fprintf(a.Out, "sse server: stopped\n")
		}
		return nil

	default:
		return term.UsageErr("unknown herdr-mod command %q\n%s", cmd, herdrModUsage)
	}
}
