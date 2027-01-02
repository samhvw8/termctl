package harness

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"
	"github.com/samhvw8/termctl/internal/term"
)

// AutoRoleResolution describes the effective auto-role setting and where it came from.
type AutoRoleResolution struct {
	Enabled      bool   `json:"enabled"`
	Value        string `json:"value"`
	Source       string `json:"source"`
	Overridden   bool   `json:"overridden,omitempty"`
	WrittenValue string `json:"written_value,omitempty"`
}

// ParseOnOffBool parses on/true/1 and off/false/0 (case-insensitive, trimmed).
func ParseOnOffBool(raw string) (val string, enabled bool, ok bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "on", "true", "1":
		return "on", true, true
	case "off", "false", "0":
		return "off", false, true
	default:
		return "", false, false
	}
}

// ConfigPathWith resolves $TERMCTL_CONFIG, else $XDG_CONFIG_HOME/termctl/config, else ~/.config/termctl/config.
func ConfigPathWith(getenv func(string) string) string {
	if getenv == nil {
		getenv = os.Getenv
	}
	if f := getenv("TERMCTL_CONFIG"); f != "" {
		return f
	}
	if x := getenv("XDG_CONFIG_HOME"); x != "" {
		return filepath.Join(x, "termctl", "config")
	}
	return filepath.Join(ExpandHome("~"), ".config", "termctl", "config")
}

// NormalizeSpaceDir trims space, expands leading ~, converts relative paths via filepath.Abs + Clean,
// and resolves symlinks on the deepest existing ancestor so /tmp/new-ws matches /private/tmp/new-ws
// both before and after the directory is created.
func NormalizeSpaceDir(dir string) string {
	s := strings.TrimSpace(dir)
	if s == "" {
		return ""
	}
	s = ExpandHome(s)
	if abs, err := filepath.Abs(s); err == nil {
		s = abs
	}
	s = filepath.Clean(s)
	if resolved, err := filepath.EvalSymlinks(s); err == nil && resolved != "" {
		return filepath.Clean(resolved)
	}
	var tail []string
	cur := s
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return s
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
		if resolved, err := filepath.EvalSymlinks(cur); err == nil && resolved != "" {
			out := filepath.Clean(resolved)
			for i := len(tail) - 1; i >= 0; i-- {
				out = filepath.Join(out, tail[i])
			}
			return filepath.Clean(out)
		}
	}
}

// StripInlineComment removes an unquoted trailing # comment while preserving quoted strings.
func StripInlineComment(line string) string {
	inDouble := false
	inSingle := false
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
			if c == '\'' {
				inSingle = false
			}
			continue
		}
		switch c {
		case '"':
			inDouble = true
		case '\'':
			inSingle = true
		case '#':
			return strings.TrimSpace(line[:i])
		}
	}
	return strings.TrimSpace(line)
}

// SplitKeyValue splits a config line into (key, value, true) on the first unquoted '='.
func SplitKeyValue(line string) (key, val string, ok bool) {
	inDouble := false
	inSingle := false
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
			if c == '\'' {
				inSingle = false
			}
			continue
		}
		switch c {
		case '"':
			inDouble = true
		case '\'':
			inSingle = true
		case '=':
			k := strings.TrimSpace(line[:i])
			v := strings.TrimSpace(line[i+1:])
			v = unquoteSimple(v)
			return k, v, k != ""
		}
	}
	return "", "", false
}

func unquoteSimple(s string) string {
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		if uq, err := strconv.Unquote(s); err == nil {
			return uq
		}
		return s[1 : len(s)-1]
	}
	if len(s) >= 2 && s[0] == '\'' && s[len(s)-1] == '\'' {
		return s[1 : len(s)-1]
	}
	return s
}

func parseTOMLAutoRoleValue(v any) (val string, enabled bool, isInherit bool, ok bool) {
	switch tv := v.(type) {
	case bool:
		if tv {
			return "on", true, false, true
		}
		return "off", false, false, true
	case int64:
		if tv == 1 {
			return "on", true, false, true
		}
		if tv == 0 {
			return "off", false, false, true
		}
		return "", false, false, false
	case string:
		if strings.EqualFold(strings.TrimSpace(tv), "inherit") {
			return "inherit", false, true, true
		}
		val, enabled, ok = ParseOnOffBool(tv)
		return val, enabled, false, ok
	default:
		return "", false, false, false
	}
}

func findLocalTermctlTOML(dir string) (string, AutoRoleResolution, bool) {
	if dir == "" {
		return "", AutoRoleResolution{}, false
	}
	cur := NormalizeSpaceDir(dir)
	home := NormalizeSpaceDir(ExpandHome("~"))
	for cur != "" {
		if home != "" && cur == home {
			break // never read ~/.termctl.toml
		}
		cand := filepath.Join(cur, ".termctl.toml")
		if data, err := os.ReadFile(cand); err == nil {
			var doc struct {
				AutoRole     any `toml:"auto_role"`
				AutoRoleDash any `toml:"auto-role"`
			}
			if _, perr := toml.Decode(string(data), &doc); perr == nil {
				raw := doc.AutoRole
				if raw == nil {
					raw = doc.AutoRoleDash
				}
				if raw != nil {
					if val, enabled, isInherit, ok := parseTOMLAutoRoleValue(raw); ok && !isInherit {
						return cand, AutoRoleResolution{
							Enabled: enabled,
							Value:   val,
							Source:  cand,
						}, true
					}
				}
			}
		}
		if _, err := os.Stat(filepath.Join(cur, ".git")); err == nil {
			break // stop at repo root inclusive
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	return "", AutoRoleResolution{}, false
}

// SpaceAutoRoleEntry represents a parsed space.<dir>.auto-role entry from the termctl config file.
type SpaceAutoRoleEntry struct {
	RawDir  string
	NormDir string
	Value   string
	Enabled bool
}

// isTableHeader checks if a comment-stripped line is a TOML table header ([...]),
// rejecting array literal lines such as `["x"]` or `[a, b]`.
func isTableHeader(clean string) (inner string, ok bool) {
	if !strings.HasPrefix(clean, "[") || !strings.HasSuffix(clean, "]") {
		return "", false
	}
	in := strings.TrimSpace(clean[1 : len(clean)-1])
	if in == "" {
		return "", false
	}
	// Reject obvious array literal lines (leading quote or unquoted comma).
	if strings.HasPrefix(in, "\"") || strings.HasPrefix(in, "'") || strings.HasPrefix(in, "[") {
		return "", false
	}
	inDouble := false
	inSingle := false
	escaped := false
	for i := 0; i < len(in); i++ {
		c := in[i]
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
			if c == '\'' {
				inSingle = false
			}
			continue
		}
		switch c {
		case '"':
			inDouble = true
		case '\'':
			inSingle = true
		case ',':
			return "", false
		}
	}
	if inDouble || inSingle {
		return "", false
	}
	return in, true
}

// ParseSpaceSectionHeader parses `[space."<dir>"]`, `[space.<dir>]`, `[global]`, or any other `[table]` header.
// Returned sectionKind is "global", "space", or "other".
func ParseSpaceSectionHeader(line string) (sectionKind string, rawDir string, ok bool) {
	clean := StripInlineComment(line)
	inner, isHdr := isTableHeader(clean)
	if !isHdr {
		return "", "", false
	}
	if strings.EqualFold(inner, "global") {
		return "global", "", true
	}
	if strings.HasPrefix(inner, "space.") {
		rest := strings.TrimSpace(strings.TrimPrefix(inner, "space."))
		if rest == "" {
			return "other", "", true
		}
		return "space", unquoteSimple(rest), true
	}
	return "other", "", true
}

// ParseSpaceKey splits "space.<dir>.auto-role" (including quoted dir segments like
// space."/Users/me/my.repo".auto-role) into (dir, subKey, true).
func ParseSpaceKey(key string) (dir, subKey string, ok bool) {
	if !strings.HasPrefix(key, "space.") {
		return "", "", false
	}
	rest := strings.TrimPrefix(key, "space.")
	// Find the last unquoted '.' separating dir from subKey.
	lastDot := -1
	inDouble := false
	inSingle := false
	escaped := false
	for i := 0; i < len(rest); i++ {
		c := rest[i]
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
			if c == '\'' {
				inSingle = false
			}
			continue
		}
		switch c {
		case '"':
			inDouble = true
		case '\'':
			inSingle = true
		case '.':
			lastDot = i
		}
	}
	if lastDot <= 0 || lastDot == len(rest)-1 {
		return unquoteSimple(rest), "", true
	}
	return unquoteSimple(strings.TrimSpace(rest[:lastDot])), strings.TrimSpace(rest[lastDot+1:]), true
}

func scanConfigAutoRole(cfgPath string) (globalVal string, globalEnabled bool, hasGlobal bool, spaces []SpaceAutoRoleEntry) {
	data, err := os.ReadFile(cfgPath)
	if err != nil {
		return "", false, false, nil
	}
	curSection := "global"
	curSpaceDir := ""
	for _, rawLine := range strings.Split(string(data), "\n") {
		line := StripInlineComment(rawLine)
		if line == "" {
			continue
		}
		if kind, sdir, ok := ParseSpaceSectionHeader(line); ok {
			curSection = kind
			curSpaceDir = sdir
			continue
		}
		if curSection == "other" {
			continue
		}
		k, v, ok := SplitKeyValue(line)
		if !ok {
			continue
		}
		if curSection == "space" && curSpaceDir != "" {
			if k == "auto-role" || k == "auto_role" {
				norm := NormalizeSpaceDir(curSpaceDir)
				if strings.EqualFold(v, "inherit") {
					spaces = filterOutSpace(spaces, norm)
				} else if val, en, ok := ParseOnOffBool(v); ok {
					spaces = filterOutSpace(spaces, norm)
					spaces = append(spaces, SpaceAutoRoleEntry{
						RawDir:  curSpaceDir,
						NormDir: norm,
						Value:   val,
						Enabled: en,
					})
				}
			}
			continue
		}
		if k == "auto-role" || k == "auto_role" {
			if val, en, ok := ParseOnOffBool(v); ok {
				globalVal, globalEnabled, hasGlobal = val, en, true
			}
			continue
		}
		if sdir, sub, ok := ParseSpaceKey(k); ok && (sub == "auto-role" || sub == "auto_role") {
			norm := NormalizeSpaceDir(sdir)
			if strings.EqualFold(v, "inherit") {
				spaces = filterOutSpace(spaces, norm)
				continue
			}
			if val, en, ok := ParseOnOffBool(v); ok {
				spaces = filterOutSpace(spaces, norm)
				spaces = append(spaces, SpaceAutoRoleEntry{
					RawDir:  sdir,
					NormDir: norm,
					Value:   val,
					Enabled: en,
				})
			}
		}
	}
	return globalVal, globalEnabled, hasGlobal, spaces
}

func filterOutSpace(entries []SpaceAutoRoleEntry, normDir string) []SpaceAutoRoleEntry {
	out := entries[:0]
	for _, e := range entries {
		if e.NormDir != normDir {
			out = append(out, e)
		}
	}
	return out
}

func dirMatchesPrefix(normDir, prefix string) bool {
	if prefix == "" {
		return false
	}
	sep := string(filepath.Separator)
	if prefix == sep {
		return strings.HasPrefix(normDir, sep)
	}
	return normDir == prefix || strings.HasPrefix(normDir, prefix+sep)
}

// ResolveAutoRole resolves the effective auto-role setting for dir using:
//  1. env TERMCTL_AUTO_ROLE
//  2. nearest workspace .termctl.toml (walking up to .git inclusive, stopping before $HOME)
//  3. longest matching per-space entry in termctl config
//  4. global auto-role in termctl config
//  5. default ("on", enabled=true)
func ResolveAutoRole(dir string, getenv func(string) string) AutoRoleResolution {
	if getenv == nil {
		getenv = os.Getenv
	}
	if raw := strings.TrimSpace(getenv("TERMCTL_AUTO_ROLE")); raw != "" {
		if val, enabled, ok := ParseOnOffBool(raw); ok {
			return AutoRoleResolution{
				Enabled: enabled,
				Value:   val,
				Source:  "env TERMCTL_AUTO_ROLE",
			}
		}
	}
	if _, res, ok := findLocalTermctlTOML(dir); ok {
		return res
	}
	cfgPath := ConfigPathWith(getenv)
	gVal, gEnabled, hasGlobal, spaces := scanConfigAutoRole(cfgPath)
	if dir != "" && len(spaces) > 0 {
		normDir := NormalizeSpaceDir(dir)
		var best *SpaceAutoRoleEntry
		for i := range spaces {
			e := &spaces[i]
			if dirMatchesPrefix(normDir, e.NormDir) {
				if best == nil || len(e.NormDir) > len(best.NormDir) {
					best = e
				}
			}
		}
		if best != nil {
			return AutoRoleResolution{
				Enabled: best.Enabled,
				Value:   best.Value,
				Source:  fmt.Sprintf("%s (space %s)", cfgPath, best.RawDir),
			}
		}
	}
	if hasGlobal {
		return AutoRoleResolution{
			Enabled: gEnabled,
			Value:   gVal,
			Source:  cfgPath,
		}
	}
	return AutoRoleResolution{
		Enabled: true,
		Value:   "on",
		Source:  "default",
	}
}

// AutoRoleEnabled reports whether automatic role promotion and auto/implicit role hooks are enabled for dir.
func AutoRoleEnabled(dir string, getenv func(string) string) bool {
	return ResolveAutoRole(dir, getenv).Enabled
}

// ListSpaceAutoRoleEntries returns all saved space.*.auto-role entries from cfgPath, sorted by NormDir.
func ListSpaceAutoRoleEntries(cfgPath string) []SpaceAutoRoleEntry {
	_, _, _, spaces := scanConfigAutoRole(cfgPath)
	sort.Slice(spaces, func(i, j int) bool {
		return spaces[i].NormDir < spaces[j].NormDir
	})
	return spaces
}

// WriteLocalAutoRoleTOML writes, updates, or removes auto_role in <NormalizeSpaceDir(dir)>/.termctl.toml,
// preserving unrelated lines, validating TOML syntax before rename, and preserving file mode (default 0644).
func WriteLocalAutoRoleTOML(dir, value string, remove bool) (string, error) {
	normDir := NormalizeSpaceDir(dir)
	if normDir == "" {
		return "", term.UsageErr("space directory is required")
	}
	path := filepath.Join(normDir, ".termctl.toml")
	var boolVal bool
	if !remove {
		_, en, ok := ParseOnOffBool(value)
		if !ok {
			return "", term.UsageErr("auto-role must be on or off (also accepts true/false/1/0), got %q", value)
		}
		boolVal = en
	}
	mode := os.FileMode(0o644)
	if fi, serr := os.Stat(path); serr == nil {
		mode = fi.Mode().Perm()
	}
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return "", term.BackendErr("config %s: %v", path, err)
	}
	var out []string
	done := false
	inSection := false
	if len(data) > 0 {
		for _, line := range strings.Split(strings.TrimRight(string(data), "\n"), "\n") {
			clean := StripInlineComment(line)
			if _, isHdr := isTableHeader(clean); isHdr {
				if !remove && !done && !inSection {
					out = append(out, fmt.Sprintf("auto_role = %t", boolVal))
					done = true
				}
				inSection = true
				out = append(out, line)
				continue
			}
			if !inSection && clean != "" {
				if k, _, ok := SplitKeyValue(clean); ok {
					if k == "auto_role" || k == "auto-role" {
						if !remove && !done {
							out = append(out, fmt.Sprintf("auto_role = %t", boolVal))
						}
						done = true
						continue
					}
				}
			}
			if line != "" || len(out) > 0 {
				out = append(out, line)
			}
		}
	}
	if !remove && !done {
		if inSection {
			// Prepend at top level so TOML does not place auto_role inside the trailing section table.
			out = append([]string{fmt.Sprintf("auto_role = %t", boolVal)}, out...)
		} else {
			out = append(out, fmt.Sprintf("auto_role = %t", boolVal))
		}
	}
	if len(out) == 0 && remove {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return "", term.BackendErr("config %s: %v", path, err)
		}
		return path, nil
	}
	body := strings.Join(out, "\n")
	if body != "" {
		body += "\n"
		var check map[string]any
		if _, derr := toml.Decode(body, &check); derr != nil {
			return "", term.UsageErr("resulting %s would be invalid TOML: %v", path, derr)
		}
	}
	if err := os.MkdirAll(normDir, 0o755); err != nil {
		return "", term.BackendErr("config %s: %v", path, err)
	}
	tmp, err := os.CreateTemp(normDir, ".termctl-*.tmp")
	if err != nil {
		return "", term.BackendErr("config %s: %v", path, err)
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write([]byte(body)); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return "", term.BackendErr("config %s: %v", path, err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return "", term.BackendErr("config %s: %v", path, err)
	}
	if err := os.Chmod(tmpName, mode); err != nil {
		os.Remove(tmpName)
		return "", term.BackendErr("config %s: %v", path, err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		os.Remove(tmpName)
		return "", term.BackendErr("config %s: %v", path, err)
	}
	return path, nil
}

// SetSpaceAutoRole updates the per-space auto-role entry in cfgPath and returns the resulting
// effective resolution for dir. value accepts "on", "off", "inherit" (removes the override),
// "toggle" (flips the current effective value), or bool aliases ("true"/"false"/"1"/"0").
func SetSpaceAutoRole(cfgPath, dir, value string, getenv func(string) string) (AutoRoleResolution, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	if strings.ContainsAny(dir, "\r\n\x00") {
		return AutoRoleResolution{}, term.UsageErr("space directory must not contain newlines or NUL bytes")
	}
	normDir := NormalizeSpaceDir(dir)
	if normDir == "" {
		return AutoRoleResolution{}, term.UsageErr("space directory is required")
	}
	if strings.ContainsAny(normDir, "\r\n\x00") {
		return AutoRoleResolution{}, term.UsageErr("space directory must not contain newlines or NUL bytes")
	}
	if strings.TrimSpace(cfgPath) == "" {
		cfgPath = ConfigPathWith(getenv)
	}
	wrappedEnv := func(k string) string {
		if k == "TERMCTL_CONFIG" {
			return cfgPath
		}
		return getenv(k)
	}
	raw := strings.ToLower(strings.TrimSpace(value))
	remove := false
	writeVal := ""
	switch raw {
	case "inherit", "unset":
		remove = true
	case "toggle":
		cur := ResolveAutoRole(normDir, wrappedEnv)
		if cur.Enabled {
			writeVal = "off"
		} else {
			writeVal = "on"
		}
	default:
		v, _, ok := ParseOnOffBool(raw)
		if !ok {
			return AutoRoleResolution{}, term.UsageErr("auto-role must be on, off, inherit, or toggle (also accepts true/false/1/0), got %q", value)
		}
		writeVal = v
	}
	if err := writeSpaceAutoRoleConfig(cfgPath, normDir, writeVal, remove); err != nil {
		return AutoRoleResolution{}, err
	}
	res := ResolveAutoRole(normDir, wrappedEnv)
	if !remove && writeVal != "" && res.Value != writeVal {
		res.Overridden = true
		res.WrittenValue = writeVal
	}
	return res, nil
}

// writeSpaceAutoRoleConfig updates or removes space.<normDir>.auto-role in cfgPath while preserving
// unrelated keys, comments, [space."..."] sections, and file permissions.
func writeSpaceAutoRoleConfig(cfgPath, normDir, value string, remove bool) error {
	mode := os.FileMode(0o644)
	if fi, serr := os.Stat(cfgPath); serr == nil {
		mode = fi.Mode().Perm()
	}
	data, err := os.ReadFile(cfgPath)
	if err != nil && !os.IsNotExist(err) {
		return term.BackendErr("config %s: %v", cfgPath, err)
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
	targetKey := "space." + normDir + ".auto-role"
	for _, line := range rawLines {
		trimmed := StripInlineComment(line)
		if kind, sdir, isHdr := ParseSpaceSectionHeader(trimmed); isHdr {
			blocks = append(blocks, cur)
			cur = block{headerKind: kind, headerLine: line}
			curSpaceDir = sdir
			continue
		}
		if cur.headerKind != "other" && trimmed != "" {
			if k, _, ok := SplitKeyValue(trimmed); ok {
				match := false
				if cur.headerKind == "space" && curSpaceDir != "" {
					if NormalizeSpaceDir(curSpaceDir) == normDir && (k == "auto-role" || k == "auto_role") {
						match = true
					}
				} else if sDir, sub, ok := ParseSpaceKey(k); ok && (sub == "auto-role" || sub == "auto_role") {
					if NormalizeSpaceDir(sDir) == normDir {
						match = true
					}
				}
				if match {
					if !remove && !done {
						if cur.headerKind == "space" {
							cur.lines = append(cur.lines, "auto-role = "+value)
						} else {
							cur.lines = append(cur.lines, targetKey+" = "+value)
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

	var out []string
	firstHeaderEmitted := false
	useSection := strings.ContainsAny(normDir, "=#\"'")
	appendNew := func() {
		if remove || done || useSection {
			return
		}
		out = append(out, targetKey+" = "+value)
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
		if useSection {
			out = append(out, fmt.Sprintf("[space.%q]", normDir), "auto-role = "+value)
		} else {
			out = append(out, targetKey+" = "+value)
		}
	}
	for len(out) > 0 && strings.TrimSpace(out[0]) == "" {
		out = out[1:]
	}
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
		return term.BackendErr("config %s: %v", cfgPath, err)
	}
	body := strings.Join(out, "\n")
	if body != "" {
		body += "\n"
	}
	tmp, err := os.CreateTemp(filepath.Dir(cfgPath), ".config-*.tmp")
	if err != nil {
		return term.BackendErr("config %s: %v", cfgPath, err)
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write([]byte(body)); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return term.BackendErr("config %s: %v", cfgPath, err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return term.BackendErr("config %s: %v", cfgPath, err)
	}
	if err := os.Chmod(tmpName, mode); err != nil {
		os.Remove(tmpName)
		return term.BackendErr("config %s: %v", cfgPath, err)
	}
	if err := os.Rename(tmpName, cfgPath); err != nil {
		os.Remove(tmpName)
		return term.BackendErr("config %s: %v", cfgPath, err)
	}
	return nil
}
