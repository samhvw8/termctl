package web

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/samhvw8/termctl/internal/harness"
	"github.com/samhvw8/termctl/internal/look"
	"github.com/samhvw8/termctl/internal/term"
)

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

func writeTermError(w http.ResponseWriter, err error) {
	var amb *harness.AmbiguousTargetError
	if errors.As(err, &amb) {
		writeJSON(w, http.StatusConflict, map[string]any{
			"error":      amb.Error(),
			"code":       "ambiguous",
			"selector":   amb.Selector,
			"folder":     amb.Folder,
			"candidates": amb.Candidates,
		})
		return
	}
	var te *term.Error
	if errors.As(err, &te) {
		switch te.Code {
		case term.CodeUsage:
			if strings.Contains(te.Msg, "not found") || strings.Contains(te.Msg, "no pane matches") {
				writeError(w, http.StatusNotFound, te.Msg)
			} else {
				writeError(w, http.StatusBadRequest, te.Msg)
			}
		case term.CodeDraft, term.CodeDialog, term.CodeGuard:
			writeError(w, http.StatusConflict, te.Msg)
		case term.CodeTimeout:
			writeError(w, http.StatusGatewayTimeout, te.Msg)
		default:
			writeError(w, http.StatusInternalServerError, te.Msg)
		}
		return
	}
	writeError(w, http.StatusInternalServerError, err.Error())
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(dst); err != nil && !errors.Is(err, io.EOF) {
		return term.UsageErr("invalid json: %v", err)
	}
	return nil
}

func (s *Server) handleSnapshot(w http.ResponseWriter, r *http.Request, _ string) {
	q := r.URL.Query()
	includeAll := q.Get("all") == "1" || q.Get("all") == "true"
	includeDoneBoard := includeAll || strings.EqualFold(strings.TrimSpace(q.Get("board")), "all")
	includeFleet := true
	if f := strings.ToLower(strings.TrimSpace(q.Get("fleet"))); f == "0" || f == "false" {
		includeFleet = false
	}
	project := q.Get("project")
	if project == "" {
		project = s.cfg.Project
	}
	snap, err := s.cp.SnapshotWithOpts(harness.SnapshotOpts{
		Project:          project,
		IncludeAllInbox:  includeAll,
		IncludeDoneBoard: includeDoneBoard,
		IncludeFleet:     includeFleet,
	})
	if err != nil {
		writeTermError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, snap)
}

func (s *Server) stateStamps() map[string]string {
	files := []string{"inbox.json", "board.json", "registry.json", "channels.json"}
	out := make(map[string]string, len(files))
	for _, f := range files {
		if st, err := os.Stat(filepath.Join(s.cp.Root, f)); err == nil {
			out[f] = fmt.Sprintf("%d:%d", st.ModTime().UnixNano(), st.Size())
		}
	}
	return out
}

func changedFiles(prev, cur map[string]string) []string {
	var changed []string
	for _, f := range []string{"inbox.json", "board.json", "registry.json", "channels.json"} {
		if prev[f] != cur[f] {
			changed = append(changed, f)
		}
	}
	return changed
}

func (s *Server) handleTelemetry(w http.ResponseWriter, r *http.Request, _ string) {
	var body struct {
		Event      string `json:"event"`
		Cmd        string `json:"cmd"`
		OK         bool   `json:"ok"`
		DurationMS int64  `json:"duration_ms"`
		Detail     string `json:"detail"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	ev := strings.TrimSpace(body.Event)
	var surface string
	switch {
	case strings.HasPrefix(ev, "herdr."):
		surface = "herdr"
	case strings.HasPrefix(ev, "web."):
		surface = "web"
	default:
		writeError(w, http.StatusBadRequest, "event must start with herdr. or web.")
		return
	}
	dur := body.DurationMS
	if dur < 0 {
		dur = 0
	} else if dur > 86400000 {
		dur = 86400000
	}
	errKind := ""
	if !body.OK {
		errKind = "client_error"
	}
	harness.NewTelemetryStore(s.cp.Root, s.cp.Clock).Record(harness.TelemetryEvent{
		Surface:    surface,
		Event:      ev,
		Cmd:        body.Cmd,
		OK:         body.OK,
		DurationMS: dur,
		ErrKind:    errKind,
		Detail:     body.Detail,
	})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleTelemetrySummary(w http.ResponseWriter, r *http.Request, _ string) {
	days := 7
	if raw := strings.TrimSpace(r.URL.Query().Get("days")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 || n > 365 {
			writeError(w, http.StatusBadRequest, "invalid days (want 0..365)")
			return
		}
		days = n
	}
	limit := 12
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 50 {
			writeError(w, http.StatusBadRequest, "invalid limit (want 1..50)")
			return
		}
		limit = n
	}
	var sinceUnix int64
	if days > 0 {
		now := time.Now().Unix()
		if s.cp.Clock != nil {
			now = int64(s.cp.Clock.Now())
		}
		sinceUnix = now - int64(days)*86400
	}
	sum, err := harness.NewTelemetryStore(s.cp.Root, s.cp.Clock).Summarize(sinceUnix, limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, sum)
}

func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request, _ string) {
	fl, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}
	start := time.Now()
	pushes := 0
	defer func() {
		harness.NewTelemetryStore(s.cp.Root, s.cp.Clock).Record(harness.TelemetryEvent{
			Surface:    surfaceFromReq(r),
			Event:      "sse.session",
			Cmd:        "GET /api/events",
			OK:         true,
			DurationMS: time.Since(start).Milliseconds(),
			Detail:     fmt.Sprintf("pushes:%d", pushes),
		})
	}()
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	_, _ = fmt.Fprintf(w, "event: ready\ndata: {\"ts\":%d}\n\n", time.Now().Unix())
	fl.Flush()

	last := s.stateStamps()
	poll := time.NewTicker(250 * time.Millisecond)
	keep := time.NewTicker(15 * time.Second)
	defer poll.Stop()
	defer keep.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-poll.C:
			cur := s.stateStamps()
			if ch := changedFiles(last, cur); len(ch) > 0 {
				last = cur
				pushes++
				b, _ := json.Marshal(map[string]any{"ts": time.Now().Unix(), "changed": ch})
				_, _ = fmt.Fprintf(w, "event: change\ndata: %s\n\n", b)
				fl.Flush()
			}
		case <-keep.C:
			_, _ = fmt.Fprint(w, ": keepalive\n\n")
			fl.Flush()
		}
	}
}

func resolveEvalDir(dir string) string {
	if dir == "" {
		return ""
	}
	abs, err := filepath.Abs(harness.ExpandHome(dir))
	if err != nil {
		return ""
	}
	if eval, err := filepath.EvalSymlinks(abs); err == nil {
		return eval
	}
	return abs
}

func isSafeProjectRoot(evalProj string) bool {
	if evalProj == "" || evalProj == "/" {
		return false
	}
	for _, sysPrefix := range []string{"/etc", "/private/etc", "/usr", "/bin", "/sbin", "/System", "/Library", "/proc", "/sys", "/dev"} {
		if _, inside := isWithinRoot(evalProj, sysPrefix); inside {
			return false
		}
	}
	if tmpRoot := resolveEvalDir(os.TempDir()); tmpRoot != "" {
		if rel, inside := isWithinRoot(evalProj, tmpRoot); inside && rel != "." && rel != "" {
			return true
		}
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		homeEval := resolveEvalDir(home)
		if rel, inside := isWithinRoot(evalProj, homeEval); inside {
			if rel == "." || rel == "" {
				return false
			}
			firstSeg, _, _ := strings.Cut(filepath.ToSlash(rel), "/")
			return firstSeg != "" && !strings.HasPrefix(firstSeg, ".")
		}
	}
	return true
}

func allowedArtifactRoots(itemProject, serverProject, stateRoot string) []string {
	var raw []string
	if serverProject != "" {
		raw = append(raw, serverProject)
	} else if itemProject != "" {
		if evalProj := resolveEvalDir(itemProject); isSafeProjectRoot(evalProj) {
			raw = append(raw, evalProj)
		}
	}
	if stateRoot != "" {
		raw = append(raw, stateRoot)
	}
	raw = append(raw,
		harness.ExpandHome("~/.cache/agent-ops"),
		harness.ExpandHome("~/.local/state/agent-ops"),
	)
	var roots []string
	for _, r := range raw {
		if eval := resolveEvalDir(r); eval != "" {
			roots = append(roots, eval)
		}
	}
	return roots
}

func isWithinRoot(path, root string) (string, bool) {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return "", false
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return rel, true
}

func isSensitiveRelPath(rel string) bool {
	if rel == "." || rel == "" {
		return true
	}
	parts := strings.Split(filepath.ToSlash(rel), "/")
	for _, seg := range parts {
		if seg == "" || seg == "." {
			continue
		}
		low := strings.ToLower(seg)
		if strings.HasPrefix(low, ".") && low != ".okf" {
			return true
		}
		if strings.Contains(low, "secret") || strings.Contains(low, "credential") ||
			strings.HasPrefix(low, "id_rsa") || strings.HasPrefix(low, "id_ed25519") ||
			strings.HasPrefix(low, "id_ecdsa") {
			return true
		}
	}
	ext := strings.ToLower(filepath.Ext(rel))
	switch ext {
	case ".pem", ".key", ".p12", ".pfx", ".sqlite", ".sqlite3", ".db":
		return true
	}
	return false
}

func readSafeArtifactPreview(artifact, itemProject, serverProject, stateRoot string) string {
	a := strings.TrimSpace(artifact)
	if a == "" || strings.HasPrefix(a, "http://") || strings.HasPrefix(a, "https://") {
		return ""
	}
	p := harness.ExpandHome(a)
	if !filepath.IsAbs(p) {
		base := itemProject
		if serverProject != "" {
			base = serverProject
		}
		if itemProject != "" && serverProject != "" {
			// Still allow resolving relative to itemProject when itemProject is inside serverProject.
			base = itemProject
		}
		if base == "" {
			return ""
		}
		p = filepath.Join(base, p)
	}
	evalPath, err := filepath.EvalSymlinks(p)
	if err != nil {
		return ""
	}
	roots := allowedArtifactRoots(itemProject, serverProject, stateRoot)
	var matchedRel string
	allowed := false
	for _, root := range roots {
		if rel, ok := isWithinRoot(evalPath, root); ok {
			allowed = true
			matchedRel = rel
			break
		}
	}
	if !allowed || isSensitiveRelPath(matchedRel) {
		return ""
	}
	st, err := os.Stat(evalPath)
	if err != nil || !st.Mode().IsRegular() || st.Size() > 512*1024 {
		return ""
	}
	ext := strings.ToLower(filepath.Ext(evalPath))
	switch ext {
	case ".md", ".txt", ".json", ".log", ".yaml", ".yml", ".toml", ".go", ".ts", ".js", ".html", ".css", "":
	default:
		return ""
	}
	raw, err := os.ReadFile(evalPath)
	if err != nil || bytes.IndexByte(raw, 0) >= 0 {
		return ""
	}
	const maxPreview = 64 * 1024
	if len(raw) > maxPreview {
		return string(raw[:maxPreview]) + "\n\n... (truncated at 64 KB)"
	}
	return string(raw)
}

func (s *Server) handleInboxGet(w http.ResponseWriter, r *http.Request, _ string) {
	id := r.PathValue("id")
	it, err := s.cp.Inbox().Get(id)
	if err != nil {
		writeTermError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"item":             it,
		"artifact_preview": readSafeArtifactPreview(it.Artifact, it.Project, s.cfg.Project, s.cp.Root),
	})
}

func (s *Server) handleInboxReply(w http.ResponseWriter, r *http.Request, actor string) {
	id := r.PathValue("id")
	var req struct {
		Pick   string `json:"pick"`
		Action string `json:"action"`
		Text   string `json:"text"`
		Note   string `json:"note"`
		Force  bool   `json:"force"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeTermError(w, err)
		return
	}
	text := strings.TrimSpace(req.Text)
	if note := strings.TrimSpace(req.Note); note != "" {
		if text != "" {
			text += " — " + note
		} else {
			text = note
		}
	}
	it, err := s.cp.ReplyAsk(id, harness.ReplyOpts{
		Pick:   req.Pick,
		Action: req.Action,
		Text:   text,
		By:     actor,
		Force:  req.Force,
	}, true)
	if err != nil {
		writeTermError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, it)
}

func (s *Server) handleInboxDismiss(w http.ResponseWriter, r *http.Request, actor string) {
	id := r.PathValue("id")
	it, err := s.cp.DismissAsk(id, actor)
	if err != nil {
		writeTermError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, it)
}

func (s *Server) handleDialogAnswer(w http.ResponseWriter, r *http.Request, _ string) {
	target := r.PathValue("target")
	var req struct {
		Choice  int    `json:"choice"`
		Expect  string `json:"expect"`
		Persist bool   `json:"persist"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeTermError(w, err)
		return
	}
	if req.Choice < 1 || req.Expect == "" {
		writeError(w, http.StatusBadRequest, "choice >= 1 and expect fingerprint are required")
		return
	}
	res, _, err := s.cp.AnswerDialog(target, req.Expect, req.Choice, req.Persist)
	if err != nil {
		writeTermError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleDialogDeny(w http.ResponseWriter, r *http.Request, _ string) {
	target := r.PathValue("target")
	var req struct {
		Expect string `json:"expect"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeTermError(w, err)
		return
	}
	if req.Expect == "" {
		writeError(w, http.StatusBadRequest, "expect fingerprint is required")
		return
	}
	res, _, err := s.cp.DenyDialog(target, req.Expect)
	if err != nil {
		writeTermError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleDialogInspect(w http.ResponseWriter, r *http.Request, _ string) {
	target := r.PathValue("target")
	res, err := s.cp.InspectDialog(target)
	if err != nil {
		writeTermError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleCoordinatorToggle(w http.ResponseWriter, r *http.Request, _ string) {
	var req struct {
		Pane    string  `json:"pane"`
		Active  bool    `json:"active"`
		Name    string  `json:"name"`
		Lead    *bool   `json:"lead"`
		Parent  *string `json:"parent"`
		Note    string  `json:"note"`
		Context string  `json:"context"`
		Project string  `json:"project"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeTermError(w, err)
		return
	}
	c, wasActive, err := s.cp.SetCoordinatorWithOpts(harness.SetCoordinatorOpts{
		Pane:    req.Pane,
		Active:  req.Active,
		Name:    req.Name,
		Lead:    req.Lead,
		Parent:  req.Parent,
		Note:    req.Note,
		Context: req.Context,
		Project: req.Project,
	})
	if err != nil {
		writeTermError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"active":      req.Active,
		"was_active":  wasActive,
		"coordinator": c,
	})
}

func (s *Server) handlePaneContext(w http.ResponseWriter, r *http.Request, _ string) {
	paneID := strings.TrimSpace(r.URL.Query().Get("pane"))
	if paneID == "" {
		writeError(w, http.StatusBadRequest, "pane query parameter is required")
		return
	}
	folder := strings.TrimSpace(r.URL.Query().Get("folder"))
	ctx, err := s.cp.ResolvePaneContext(paneID, folder)
	if err != nil {
		writeTermError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ctx)
}

func (s *Server) handlePaneRole(w http.ResponseWriter, r *http.Request, _ string) {
	var req harness.AssignRoleOpts
	if err := decodeJSON(w, r, &req); err != nil {
		writeTermError(w, err)
		return
	}
	res, err := s.cp.AssignRole(req)
	if err != nil {
		writeTermError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handlePaneAttach(w http.ResponseWriter, r *http.Request, _ string) {
	var req struct {
		Pane     string `json:"pane"`
		To       string `json:"to"`
		Owner    string `json:"owner"`
		Project  string `json:"project"`
		Name     string `json:"name"`
		About    string `json:"about"`
		SubDepth *int   `json:"sub_depth"`
		Notify   bool   `json:"notify"`
		Force    bool   `json:"force"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeTermError(w, err)
		return
	}
	opts := harness.AttachPaneOpts{
		Pane:     req.Pane,
		To:       req.To,
		Owner:    req.Owner,
		Project:  req.Project,
		Name:     req.Name,
		About:    req.About,
		HasAbout: req.About != "",
		Notify:   req.Notify,
		Force:    req.Force,
	}
	if req.SubDepth != nil {
		opts.SubDepth = *req.SubDepth
		opts.HasSubDepth = true
	}
	res, err := s.cp.AttachPane(opts)
	if err != nil {
		writeTermError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handlePaneAdoptBatch(w http.ResponseWriter, r *http.Request, _ string) {
	var req struct {
		Owner string   `json:"owner"`
		Panes []string `json:"panes"`
		Force bool     `json:"force"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeTermError(w, err)
		return
	}
	res, err := s.cp.AdoptPanes(req.Owner, req.Panes, req.Force)
	if err != nil {
		writeTermError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleConfigAutoRole(w http.ResponseWriter, r *http.Request, _ string) {
	var req struct {
		Space  string `json:"space"`
		Value  string `json:"value"`
		Toggle bool   `json:"toggle"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeTermError(w, err)
		return
	}
	res, err := s.cp.SetAutoRole(req.Space, req.Value, req.Toggle)
	if err != nil {
		writeTermError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleNoteRead(w http.ResponseWriter, r *http.Request, _ string) {
	rawPath := strings.TrimSpace(r.URL.Query().Get("path"))
	if rawPath == "" {
		writeError(w, http.StatusBadRequest, "path query parameter is required")
		return
	}
	expanded := harness.ExpandHome(rawPath)
	if !filepath.IsAbs(expanded) {
		writeError(w, http.StatusForbidden, "note path must be absolute")
		return
	}
	evalPath, err := filepath.EvalSymlinks(expanded)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			writeError(w, http.StatusNotFound, "note not found")
			return
		}
		writeError(w, http.StatusForbidden, "invalid note path")
		return
	}
	allowedRoots := []string{
		resolveEvalDir(harness.ExpandHome("~/.local/state/agent-ops")),
		resolveEvalDir(harness.ExpandHome("~/.cache/agent-ops")),
	}
	if s.cp.Root != "" {
		if sr := resolveEvalDir(s.cp.Root); sr != "" {
			allowedRoots = append(allowedRoots, sr)
		}
	}
	matchedRel := ""
	allowed := false
	for _, root := range allowedRoots {
		if root == "" {
			continue
		}
		if rel, ok := isWithinRoot(evalPath, root); ok {
			allowed = true
			matchedRel = rel
			break
		}
	}
	if !allowed || isSensitiveRelPath(matchedRel) {
		writeError(w, http.StatusForbidden, "note path outside allowed agent-ops roots")
		return
	}
	st, err := os.Stat(evalPath)
	if err != nil {
		writeError(w, http.StatusNotFound, "note not found")
		return
	}
	if !st.Mode().IsRegular() {
		writeError(w, http.StatusBadRequest, "note path is not a regular file")
		return
	}
	raw, err := os.ReadFile(evalPath)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if bytes.IndexByte(raw, 0) >= 0 {
		writeError(w, http.StatusBadRequest, "note file is binary")
		return
	}
	const maxNote = 64 * 1024
	content := string(raw)
	if len(raw) > maxNote {
		content = string(raw[:maxNote]) + "\n\n... (truncated at 64 KB)"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"path":    rawPath,
		"content": content,
	})
}

func (s *Server) handleBoardPost(w http.ResponseWriter, r *http.Request, actor string) {
	var req struct {
		Title    string   `json:"title"`
		Oracle   string   `json:"oracle"`
		Paths    []string `json:"paths"`
		Risk     string   `json:"risk"`
		Spec     string   `json:"spec"`
		Project  string   `json:"project"`
		Priority int      `json:"priority"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeTermError(w, err)
		return
	}
	project := req.Project
	if project == "" {
		project = s.cfg.Project
	}
	it, err := s.cp.Board().Post(harness.BoardPostOpts{
		Title:    req.Title,
		Oracle:   req.Oracle,
		Paths:    req.Paths,
		Risk:     req.Risk,
		Spec:     req.Spec,
		Project:  project,
		Priority: req.Priority,
		Actor:    actor,
	})
	if err != nil {
		writeTermError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, it)
}

func (s *Server) handleBoardRelease(w http.ResponseWriter, r *http.Request, _ string) {
	id := r.PathValue("id")
	var req struct {
		Status  string `json:"status"`
		Summary string `json:"summary"`
		Force   *bool  `json:"force"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeTermError(w, err)
		return
	}
	if req.Status == "" {
		req.Status = "open"
	}
	force := true
	if req.Force != nil {
		force = *req.Force
	}
	it, err := s.cp.Board().Release(id, harness.BoardReleaseOpts{
		Status:  req.Status,
		Summary: req.Summary,
		Force:   force,
	})
	if err != nil {
		writeTermError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, it)
}

func (s *Server) handlePaneRead(w http.ResponseWriter, r *http.Request, _ string) {
	backend := r.PathValue("backend")
	id := r.PathValue("id")
	n := 60
	if raw := r.URL.Query().Get("lines"); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 && parsed <= 200 {
			n = parsed
		}
	}
	lines, err := s.cp.ReadPane(id, backend, nil, n)
	if err != nil {
		writeTermError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"lines": lines})
}

func (s *Server) handlePaneImage(w http.ResponseWriter, r *http.Request, _ string) {
	backend := r.PathValue("backend")
	id := r.PathValue("id")
	px := look.MinPx
	if raw := r.URL.Query().Get("px"); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed >= look.MinPx && parsed <= look.MaxPx {
			px = parsed
		}
	}
	_, ch, err := look.Cell(px)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	n := min(40, look.MaxRows(ch))
	if raw := r.URL.Query().Get("lines"); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
			n = min(parsed, look.MaxRows(ch))
		}
	}
	_, _, plain, styled, err := s.cp.CapturePaneRaw(id, backend, nil, n)
	if err != nil {
		writeTermError(w, err)
		return
	}
	var pngData []byte
	if styled != nil {
		pngData, _, err = look.RenderStyled(styled, px)
	} else {
		pngData, _, err = look.Render(plain, px)
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(pngData)
}

func (s *Server) handlePaneSend(w http.ResponseWriter, r *http.Request, _ string) {
	backend := r.PathValue("backend")
	id := r.PathValue("id")
	var req struct {
		Text string `json:"text"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeTermError(w, err)
		return
	}
	if err := s.cp.SendPane(id, backend, nil, req.Text); err != nil {
		writeTermError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handlePaneInterrupt(w http.ResponseWriter, r *http.Request, _ string) {
	backend := r.PathValue("backend")
	id := r.PathValue("id")
	if err := s.cp.InterruptPane(id, backend, nil); err != nil {
		writeTermError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleTaskArchive(w http.ResponseWriter, r *http.Request, _ string) {
	id := r.PathValue("id")
	var req struct {
		Force bool `json:"force"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeTermError(w, err)
		return
	}
	t, err := s.cp.ArchiveTask(id, req.Force)
	if err != nil {
		writeTermError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "task": t})
}

func (s *Server) handleTasksArchiveSettled(w http.ResponseWriter, _ *http.Request, _ string) {
	ids, err := s.cp.ArchiveAllSettledTasks()
	if err != nil {
		writeTermError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "archived": ids, "count": len(ids)})
}

func (s *Server) handleScopeArchive(w http.ResponseWriter, r *http.Request, _ string) {
	id := r.PathValue("id")
	sv, err := s.cp.ArchiveScope(id)
	if err != nil {
		writeTermError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "scope": sv})
}

func (s *Server) handleStateGC(w http.ResponseWriter, r *http.Request, _ string) {
	var req struct {
		DryRun         bool   `json:"dry_run"`
		ArchiveAfter   string `json:"archive_after"`
		PurgeAfter     string `json:"purge_after"`
		ArchiveSettled bool   `json:"archive_settled"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeTermError(w, err)
		return
	}
	archiveAfter := s.gcArchiveAfter()
	if strings.TrimSpace(req.ArchiveAfter) != "" {
		d, err := harness.ParseRetentionDuration(req.ArchiveAfter)
		if err != nil {
			writeTermError(w, err)
			return
		}
		archiveAfter = d
	}
	purgeAfter := s.gcPurgeAfter()
	if strings.TrimSpace(req.PurgeAfter) != "" {
		d, err := harness.ParseRetentionDuration(req.PurgeAfter)
		if err != nil {
			writeTermError(w, err)
			return
		}
		purgeAfter = d
	}
	res, err := s.cp.RunGCContext(r.Context(), harness.GCOptions{
		DryRun:         req.DryRun,
		ArchiveAfter:   archiveAfter,
		PurgeAfter:     purgeAfter,
		ArchiveSettled: req.ArchiveSettled,
	})
	if err != nil {
		writeTermError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}
