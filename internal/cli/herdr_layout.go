package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/samhvw8/termctl/internal/harness"
	"github.com/samhvw8/termctl/internal/term"
)

const (
	defaultHerdrLayoutName = "termctl"
	defaultHerdrLayoutFrom = "main"
	defaultHerdrInboxWidth = 360
)

var (
	layoutNameRe   = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
	shippedLayouts = map[string]bool{
		"main":      true,
		"terminals": true,
		"win98":     true,
	}
	runHerdrSwitch = func(name string) error {
		out, err := exec.Command("herdr-app", "do", "layout.switch", fmt.Sprintf(`{"name":%q}`, name)).CombinedOutput()
		if err != nil {
			msg := strings.TrimSpace(string(out))
			if msg != "" {
				return fmt.Errorf("%w: %s", err, msg)
			}
			return err
		}
		return nil
	}
)

type herdrLayoutOpts struct {
	Name       string
	From       string
	LayoutsDir string
	Width      int
	Force      bool
	DryRun     bool
	Switch     bool
}

type herdrLayoutReport struct {
	PaneHeaders int
	InboxAdded  bool
}

func defaultHerdrAppHome() string {
	if base := os.Getenv("HERDR_APP_HOME"); base != "" {
		return base
	}
	return filepath.Join(harness.ExpandHome("~"), ".config", "herdr-app")
}

func defaultHerdrLayoutsRoot() string {
	return filepath.Join(defaultHerdrAppHome(), "layouts")
}

func validateLayoutName(name string) error {
	if name == "" || !layoutNameRe.MatchString(name) {
		return term.UsageErr("invalid layout name %q (use letters, digits, '-' or '_')", name)
	}
	if shippedLayouts[name] {
		return term.Errf(term.CodeGuard, "refusing to overwrite Herdr shipped layout %q; choose a personal layout name such as %q", name, defaultHerdrLayoutName)
	}
	return nil
}

func validateSourceLayoutName(name string) error {
	if name == "" || !layoutNameRe.MatchString(name) {
		return term.UsageErr("invalid source layout name %q (use letters, digits, '-' or '_')", name)
	}
	return nil
}

func patchHerdrLayout(srcBytes []byte, name string, width int) ([]byte, herdrLayoutReport, error) {
	if width == 0 {
		width = defaultHerdrInboxWidth
	}
	if width < 120 || width > 800 {
		return nil, herdrLayoutReport{}, term.UsageErr("layout width must be between 120 and 800 px, got %d", width)
	}
	var root map[string]any
	if err := json.Unmarshal(srcBytes, &root); err != nil {
		return nil, herdrLayoutReport{}, term.BackendErr("parse source layout: %v", err)
	}
	var rep herdrLayoutReport
	hasInbox := false

	var walk func(v any)
	walk = func(v any) {
		switch node := v.(type) {
		case map[string]any:
			if content, ok := node["content"].(map[string]any); ok {
				if mod, ok := content["mod"].(string); ok && mod == "termctl-inbox" {
					hasInbox = true
				}
			}
			if paneObj, ok := node["pane"].(map[string]any); ok {
				if header, ok := paneObj["header"].(map[string]any); ok {
					if content, ok := header["content"].(map[string]any); ok {
						if mod, ok := content["mod"].(string); ok {
							if mod == "sheet-pane" || mod == "pane" || mod == "termctl-pane" {
								content["mod"] = "termctl-pane"
								rep.PaneHeaders++
							}
						}
					}
				}
			}
			for _, child := range node {
				walk(child)
			}
		case []any:
			for _, item := range node {
				walk(item)
			}
		}
	}
	walk(root)

	if !hasInbox {
		inboxBlock := map[string]any{
			"id":      "termctl-inbox-panel",
			"type":    "block",
			"content": map[string]any{"mod": "termctl-inbox"},
			"size":    map[string]any{"px": width},
			"min":     72,
			"max":     520,
		}
		if rootType, _ := root["type"].(string); rootType == "row" {
			if children, ok := root["children"].([]any); ok {
				root["children"] = append(children, inboxBlock)
				rep.InboxAdded = true
			}
		}
		if !rep.InboxAdded {
			lookKeys := map[string]bool{
				"background":       true,
				"titlebar":         true,
				"traffic_lights":   true,
				"terminal_padding": true,
				"options":          true,
				"preview":          true,
				"theme":            true,
				"fonts":            true,
				"colors":           true,
				"sounds":           true,
				"movable":          true,
				"window_drag":      true,
			}
			outer := map[string]any{
				"id":   "root",
				"type": "row",
			}
			inner := map[string]any{}
			for k, v := range root {
				if lookKeys[k] {
					outer[k] = v
				} else {
					inner[k] = v
				}
			}
			if id, _ := inner["id"].(string); id == "" || id == "root" {
				inner["id"] = "main-content"
			}
			outer["children"] = []any{inner, inboxBlock}
			root = outer
			rep.InboxAdded = true
		}
	}
	root["title"] = fmt.Sprintf("Herdr (%s)", name)

	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(root); err != nil {
		return nil, herdrLayoutReport{}, term.BackendErr("encode layout: %v", err)
	}
	return buf.Bytes(), rep, nil
}

func canonicalJSONBytes(raw []byte) ([]byte, error) {
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, err
	}
	return json.Marshal(v)
}

func writeAtomicFile(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = os.Remove(tmpName)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		cleanup()
		return err
	}
	return nil
}

func installHerdrLayout(out io.Writer, opts herdrLayoutOpts) error {
	name := strings.TrimSpace(opts.Name)
	if name == "" {
		name = defaultHerdrLayoutName
	}
	if err := validateLayoutName(name); err != nil {
		return err
	}
	from := strings.TrimSpace(opts.From)
	if from == "" {
		from = defaultHerdrLayoutFrom
	}
	if err := validateSourceLayoutName(from); err != nil {
		return err
	}
	layoutsDir := strings.TrimSpace(opts.LayoutsDir)
	if layoutsDir == "" {
		layoutsDir = defaultHerdrLayoutsRoot()
	} else {
		layoutsDir = harness.ExpandHome(layoutsDir)
	}
	srcPath := filepath.Join(layoutsDir, from+".json")
	srcBytes, err := os.ReadFile(srcPath)
	if err != nil {
		return term.BackendErr("read source layout %s: %v", srcPath, err)
	}
	patched, rep, err := patchHerdrLayout(srcBytes, name, opts.Width)
	if err != nil {
		return err
	}
	if opts.DryRun {
		_, err = out.Write(patched)
		return err
	}
	dstPath := filepath.Join(layoutsDir, name+".json")
	if existing, err := os.ReadFile(dstPath); err == nil {
		wantCanon, werr := canonicalJSONBytes(patched)
		gotCanon, gerr := canonicalJSONBytes(existing)
		if werr == nil && gerr == nil && bytes.Equal(wantCanon, gotCanon) {
			fmt.Fprintf(out, "layout %s: already up to date (%s)\n", name, dstPath)
			if opts.Switch {
				switchHerdrLayout(out, name)
			}
			return nil
		}
		if !opts.Force {
			return term.Errf(term.CodeGuard, "layout %s already exists and differs from patched %s.json (%s); pass --force to back up and overwrite", name, from, dstPath)
		}
		bakPath := fmt.Sprintf("%s.bak-%d", dstPath, time.Now().Unix())
		if err := writeAtomicFile(bakPath, existing, 0o644); err != nil {
			return term.BackendErr("backup layout %s: %v", bakPath, err)
		}
		fmt.Fprintf(out, "backed up existing layout to %s\n", bakPath)
	} else if !os.IsNotExist(err) {
		return term.BackendErr("read layout %s: %v", dstPath, err)
	}
	if err := writeAtomicFile(dstPath, patched, 0o644); err != nil {
		return term.BackendErr("write layout %s: %v", dstPath, err)
	}
	inboxMsg := "already present"
	if rep.InboxAdded {
		inboxMsg = "added"
	}
	fmt.Fprintf(out, "wrote layout %s (%s; %d pane header(s) updated, inbox %s)\n", name, dstPath, rep.PaneHeaders, inboxMsg)
	if opts.Switch {
		switchHerdrLayout(out, name)
	}
	return nil
}

func switchHerdrLayout(out io.Writer, name string) {
	if err := runHerdrSwitch(name); err != nil {
		fmt.Fprintf(out, "could not switch Herdr layout automatically (%v); run: herdr-app do layout.switch '{\"name\":%q}'\n", err, name)
		return
	}
	fmt.Fprintf(out, "switched Herdr layout to %s\n", name)
}

func describeHerdrLayoutStatus(layoutsDir, name, from string) string {
	if name == "" {
		name = defaultHerdrLayoutName
	}
	if from == "" {
		from = defaultHerdrLayoutFrom
	}
	if layoutsDir == "" {
		layoutsDir = defaultHerdrLayoutsRoot()
	} else {
		layoutsDir = harness.ExpandHome(layoutsDir)
	}
	dstPath := filepath.Join(layoutsDir, name+".json")
	dstInfo, err := os.Stat(dstPath)
	if err != nil {
		return fmt.Sprintf("layout %s: not installed (%s)", name, dstPath)
	}
	srcPath := filepath.Join(layoutsDir, from+".json")
	srcInfo, err := os.Stat(srcPath)
	if err != nil {
		return fmt.Sprintf("layout %s: installed (%s; source %s.json missing)", name, dstPath, from)
	}
	srcBytes, err := os.ReadFile(srcPath)
	if err != nil {
		return fmt.Sprintf("layout %s: installed (%s; cannot read %s.json)", name, dstPath, from)
	}
	dstBytes, err := os.ReadFile(dstPath)
	if err != nil {
		return fmt.Sprintf("layout %s: installed (%s; cannot read)", name, dstPath)
	}
	expected, _, err := patchHerdrLayout(srcBytes, name, defaultHerdrInboxWidth)
	if err != nil {
		return fmt.Sprintf("layout %s: installed (%s)", name, dstPath)
	}
	wantCanon, werr := canonicalJSONBytes(expected)
	gotCanon, gerr := canonicalJSONBytes(dstBytes)
	if werr == nil && gerr == nil && bytes.Equal(wantCanon, gotCanon) {
		return fmt.Sprintf("layout %s: up to date (%s)", name, dstPath)
	}
	if srcInfo.ModTime().After(dstInfo.ModTime()) {
		return fmt.Sprintf("layout %s: out of date — %s.json updated (%s)", name, from, dstPath)
	}
	return fmt.Sprintf("layout %s: installed (custom, %s)", name, dstPath)
}
