package cli

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/samhvw8/termctl/internal/harness"
	"github.com/samhvw8/termctl/internal/term"
	rexmod "github.com/samhvw8/termctl/rex-mod"
)

const rexModUsage = `usage: harness-ops rex-mod <install|status> [options]

  install [--dir PATH] [--wire] [--bind] [--reload] [--force]
                                              install termctl.lua into Rex config dir (~/.config/rex),
                                              optionally wire require("termctl") into init.lua (--wire),
                                              enable default keybindings (--bind), and run rex config check/reload (--reload)
  status [--dir PATH]                         show termctl.lua install/drift state, init.lua wiring, and Rex CLI status`

const (
	rexWireStart = "-- termctl-start"
	rexWireEnd   = "-- termctl-end"
)

func defaultRexConfigDir() string {
	if rc := strings.TrimSpace(os.Getenv("REX_CONFIG")); rc != "" {
		return filepath.Dir(harness.ExpandHome(rc))
	}
	if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdg != "" {
		return filepath.Join(xdg, "rex")
	}
	return filepath.Join(harness.ExpandHome("~"), ".config", "rex")
}

func stripLuaLineComment(line string) string {
	inSingle := false
	inDouble := false
	escaped := false
	for i := 0; i < len(line); i++ {
		c := line[i]
		if escaped {
			escaped = false
			continue
		}
		if inDouble {
			if c == '\\' {
				escaped = true
			} else if c == '"' {
				inDouble = false
			}
			continue
		}
		if inSingle {
			if c == '\\' {
				escaped = true
			} else if c == '\'' {
				inSingle = false
			}
			continue
		}
		if c == '"' {
			inDouble = true
		} else if c == '\'' {
			inSingle = true
		} else if c == '-' && i+1 < len(line) && line[i+1] == '-' {
			return line[:i]
		}
	}
	return line
}

func rexInitHasRequire(content string) bool {
	for _, line := range strings.Split(content, "\n") {
		code := stripLuaLineComment(line)
		if strings.Contains(code, `require("termctl")`) || strings.Contains(code, `require('termctl')`) {
			return true
		}
	}
	return false
}

func rexInitHasBindDefaults(content string) bool {
	for _, line := range strings.Split(content, "\n") {
		if strings.Contains(stripLuaLineComment(line), "bind_defaults(") {
			return true
		}
	}
	return false
}

func wireRexInitLua(initPath string, bind bool) (bool, error) {
	raw, err := os.ReadFile(initPath)
	if err != nil && !os.IsNotExist(err) {
		return false, term.BackendErr("rex-mod install: read %s: %v", initPath, err)
	}
	content := string(raw)
	if !strings.Contains(content, rexWireStart) && rexInitHasRequire(content) {
		return false, nil
	}

	var block strings.Builder
	block.WriteString(rexWireStart + "\n")
	block.WriteString(`local termctl = require("termctl")` + "\n")
	if bind {
		block.WriteString("termctl.bind_defaults()\n")
	}
	block.WriteString(rexWireEnd + "\n")
	snippet := block.String()

	var next string
	if start := strings.Index(content, rexWireStart); start >= 0 {
		if end := strings.Index(content[start:], rexWireEnd); end >= 0 {
			endPos := start + end + len(rexWireEnd)
			if endPos < len(content) && content[endPos] == '\n' {
				endPos++
			}
			next = content[:start] + snippet + content[endPos:]
		} else {
			return false, term.UsageErr("rex-mod install: found %q without matching %q in %s", rexWireStart, rexWireEnd, initPath)
		}
	} else {
		if content != "" && !strings.HasSuffix(content, "\n") {
			content += "\n"
		}
		if content != "" {
			content += "\n"
		}
		next = content + snippet
	}
	if next == string(raw) {
		return false, nil
	}
	mode := os.FileMode(0o644)
	if fi, serr := os.Stat(initPath); serr == nil {
		mode = fi.Mode().Perm()
	}
	if err := os.MkdirAll(filepath.Dir(initPath), 0o755); err != nil {
		return false, term.BackendErr("rex-mod install: %v", err)
	}
	if err := os.WriteFile(initPath, []byte(next), mode); err != nil {
		return false, term.BackendErr("rex-mod install: write %s: %v", initPath, err)
	}
	return true, nil
}

func (a *App) rexModCmd(rest []string, o *Options) error {
	if len(rest) == 0 {
		return term.UsageErr("%s", rexModUsage)
	}
	sub, args := rest[0], rest[1:]
	switch sub {
	case "-h", "--help", "help":
		fmt.Fprintln(a.Out, rexModUsage)
		return nil

	case "install":
		p, err := parseArgs(args, []string{"--wire", "--bind", "--reload", "--force"}, []string{"--dir"}, 0)
		if err != nil {
			return err
		}
		if err := applyOptions(p, o); err != nil {
			return err
		}
		dir := defaultRexConfigDir()
		if v := strings.TrimSpace(p.vals["--dir"]); v != "" {
			dir = harness.ExpandHome(v)
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return term.BackendErr("rex-mod install: %v", err)
		}
		dst := filepath.Join(dir, "termctl.lua")
		if existing, rerr := os.ReadFile(dst); rerr == nil && !bytes.Equal(existing, rexmod.TermctlRexLua) && !p.bools["--force"] {
			return term.UsageErr("rex-mod install: %s differs from embedded version (pass --force to overwrite)", dst)
		}
		if err := os.WriteFile(dst, rexmod.TermctlRexLua, 0o644); err != nil {
			return term.BackendErr("rex-mod install: %v", err)
		}
		fmt.Fprintf(a.Out, "installed termctl.lua to %s\n", dst)

		initPath := filepath.Join(dir, "init.lua")
		if p.bools["--wire"] || p.bools["--bind"] {
			changed, err := wireRexInitLua(initPath, p.bools["--bind"])
			if err != nil {
				return err
			}
			if changed {
				fmt.Fprintf(a.Out, "wired termctl into %s\n", initPath)
			} else {
				fmt.Fprintf(a.Out, "init.lua already requires termctl (%s)\n", initPath)
				if p.bools["--bind"] {
					if raw, rerr := os.ReadFile(initPath); rerr == nil && !rexInitHasBindDefaults(string(raw)) {
						fmt.Fprintf(a.Err, "note: init.lua has a manual require(\"termctl\") without termctl.bind_defaults(); add it manually to enable default shortcuts\n")
					}
				}
			}
		} else {
			fmt.Fprintf(a.Out, "next: add `require(\"termctl\")` to %s (or re-run with --wire)\n", initPath)
		}

		if p.bools["--reload"] {
			bin := term.RexBin()
			if bin == "" {
				return term.BackendErr("rex-mod install --reload: rex CLI not found")
			}
			if out, err := exec.Command(bin, "--autostart=false", "config", "check", initPath).CombinedOutput(); err != nil {
				return term.BackendErr("rex config check failed: %v\n%s", err, strings.TrimSpace(string(out)))
			}
			if filepath.Clean(dir) != filepath.Clean(defaultRexConfigDir()) {
				fmt.Fprintf(a.Out, "config check passed; skipped reload for custom --dir %s\n", dir)
				return nil
			}
			addr := term.RexServerAddr()
			if addr == "" {
				fmt.Fprintln(a.Out, "config check passed; no Rex server is running (skipped reload)")
				return nil
			}
			if out, err := exec.Command(bin, "-S", addr, "--autostart=false", "config", "reload").CombinedOutput(); err != nil {
				return term.BackendErr("rex config reload failed: %v\n%s", err, strings.TrimSpace(string(out)))
			}
			fmt.Fprintln(a.Out, "reloaded Rex configuration")
		}
		return nil

	case "status":
		p, err := parseArgs(args, nil, []string{"--dir"}, 0)
		if err != nil {
			return err
		}
		if err := applyOptions(p, o); err != nil {
			return err
		}
		dir := defaultRexConfigDir()
		if v := strings.TrimSpace(p.vals["--dir"]); v != "" {
			dir = harness.ExpandHome(v)
		}
		luaPath := filepath.Join(dir, "termctl.lua")
		raw, err := os.ReadFile(luaPath)
		switch {
		case os.IsNotExist(err):
			fmt.Fprintf(a.Out, "termctl.lua: missing (%s)\n", luaPath)
		case err != nil:
			fmt.Fprintf(a.Out, "termctl.lua: error (%v)\n", err)
		case bytes.Equal(raw, rexmod.TermctlRexLua):
			fmt.Fprintf(a.Out, "termctl.lua: installed (%s)\n", luaPath)
		default:
			fmt.Fprintf(a.Out, "termctl.lua: drifted (%s)\n", luaPath)
		}
		initPath := filepath.Join(dir, "init.lua")
		initRaw, ierr := os.ReadFile(initPath)
		switch {
		case os.IsNotExist(ierr):
			fmt.Fprintf(a.Out, "init.lua: missing (%s)\n", initPath)
		case ierr != nil:
			fmt.Fprintf(a.Out, "init.lua: error (%v)\n", ierr)
		case rexInitHasRequire(string(initRaw)):
			fmt.Fprintf(a.Out, "init.lua: wired (%s)\n", initPath)
		default:
			fmt.Fprintf(a.Out, "init.lua: not wired (%s)\n", initPath)
		}
		if bin := term.RexBin(); bin != "" {
			fmt.Fprintf(a.Out, "rex cli: %s\n", bin)
		} else {
			fmt.Fprintln(a.Out, "rex cli: not found")
		}
		return nil

	default:
		return term.UsageErr("unknown rex-mod subcommand %q\n%s", sub, rexModUsage)
	}
}
