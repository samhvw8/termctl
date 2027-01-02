-- termctl.lua — Rex command palette & role/attach actions for termctl / harness-ops.
--
-- Install via:
--   harness-ops rex-mod install --wire --reload
--
-- Or manually copy into ~/.config/rex/termctl.lua and add to ~/.config/rex/init.lua:
--   local termctl = require("termctl")
--   -- optional keybindings:
--   -- termctl.bind_defaults()
--
-- All rex.ui.pick / rex.ui.input calls stay directly inside action run() bodies
-- (never inside pcall, xpcall, rex.invoke, or top-level load), matching Rex's docs.

local M = {}

local cfg = {
  bin = nil,
}

local SIDEBAR_LABEL = "Termctl Sidebar"

local KNOWN_AGENTS = {
  claude = true,
  codex = true,
  opencode = true,
  omp = true,
  agy = true,
  antigravity = true,
  gemini = true,
  pi = true,
  aider = true,
  qwen = true,
  droid = true,
  vibe = true,
  crush = true,
  copilot = true,
  cursor = true,
}

local GENERIC_NAMES = {
  [""] = true,
  ["~"] = true,
  ["/"] = true,
  space = true,
  home = true,
  tmp = true,
  workspace = true,
}

local ROOT_PROBE_SCRIPT = [[
d="$1"; shift
case "$d" in
  "~") d="$HOME" ;;
  "~/"*) d="$HOME/${d#~/}" ;;
esac
[ -d "$d" ] || exit 1
if command -v git >/dev/null 2>&1; then
  g=$(git -C "$d" rev-parse --path-format=absolute --git-common-dir 2>/dev/null || true)
  case "$g" in
    */.git)
      r="${g%/.git}"
      [ -n "$r" ] || r="/"
      printf 'git\t%s\n' "$r"
      exit 0
      ;;
  esac
  t=$(git -C "$d" rev-parse --show-toplevel 2>/dev/null || true)
  if [ -n "$t" ]; then
    printf 'git\t%s\n' "$t"
    exit 0
  fi
fi
found=""
cur="$d"
while [ -n "$cur" ] && [ "$cur" != "/" ]; do
  [ "$cur" = "$HOME" ] && break
  [ "$cur" = "/tmp" ] && break
  [ "$cur" = "/private/tmp" ] && break
  stop_hit=0
  for s in "$@"; do
    case "$s" in
      "~") s="$HOME" ;;
      "~/"*) s="$HOME/${s#~/}" ;;
    esac
    if [ "$cur" = "$s" ]; then
      stop_hit=1
      break
    fi
  done
  [ "$stop_hit" -eq 1 ] && break
  for m in .git AGENTS.md CLAUDE.md .okf mise.toml package.json go.mod Cargo.toml pyproject.toml; do
    if [ -e "$cur/$m" ]; then
      found="$cur"
      break
    fi
  done
  parent=$(dirname "$cur")
  [ "$parent" = "$cur" ] && break
  cur="$parent"
done
if [ -n "$found" ]; then
  printf 'marker\t%s\n' "$found"
  exit 0
fi
exit 1
]]

local function find_bin()
  if cfg.bin and cfg.bin ~= "" then
    return cfg.bin
  end
  local probe = rex.exec({ "which", "harness-ops" }, { timeout = 3 })
  if probe and probe.ok then
    local p = probe.stdout:gsub("%s+$", "")
    if p ~= "" then
      return p
    end
  end
  local home = os.getenv("HOME")
  if home and home ~= "" then
    return home .. "/.local/bin/harness-ops"
  end
  return "harness-ops"
end

local function strip_block_prefix(id)
  return (tostring(id or "")):gsub("^block:", "")
end

local function pane_id_from_block(block_id)
  if not block_id or block_id == "" then
    return nil
  end
  return "rex:" .. strip_block_prefix(block_id)
end

local function block_id_from_pane(pane_id)
  if type(pane_id) ~= "string" then
    return nil
  end
  if pane_id:sub(1, 4) == "rex:" then
    return "block:" .. pane_id:sub(5)
  end
  return nil
end

local function require_pane_id(ctx)
  local pid = pane_id_from_block(ctx and ctx.block_id)
  if not pid then
    error("no focused Rex block", 0)
  end
  return pid
end

local function normalize_cwd(raw)
  if type(raw) ~= "string" or raw == "" then
    return nil
  end
  local s = raw
  if s:sub(1, 7) == "file://" then
    s = s:gsub("^file://[^/]*", "")
    s = s:gsub("%%(%x%x)", function(h)
      return string.char(tonumber(h, 16))
    end)
  end
  return s ~= "" and s or nil
end

local function norm_path(p)
  if type(p) ~= "string" then
    return ""
  end
  local s = p:match("^%s*(.-)%s*$") or ""
  if s == "" then
    return ""
  end
  s = s:gsub("/+$", "")
  return s == "" and "/" or s
end

local function base_name(p)
  local n = norm_path(p)
  if n == "" or n == "/" then
    return "space"
  end
  local name = n:match("([^/]+)$")
  return (name and name ~= "") and name or "space"
end

local function expand_home(p)
  local s = norm_path(p)
  if s == "" then
    return ""
  end
  local home = norm_path(os.getenv("HOME") or "")
  if home == "" then
    return s
  end
  if s == "~" then
    return home
  end
  if s:sub(1, 2) == "~/" then
    return home .. s:sub(2)
  end
  return s
end

local function short_path(p)
  local n = norm_path(p)
  if n == "" then
    return ""
  end
  local home = norm_path(os.getenv("HOME") or "")
  if home ~= "" then
    if n == home then
      return "~"
    end
    if n:sub(1, #home + 1) == home .. "/" then
      return "~" .. n:sub(#home + 1)
    end
  end
  return n
end

local function strict_ancestors(dir)
  local out = {}
  local cur = norm_path(dir)
  while cur ~= "" and cur ~= "/" and cur ~= "~" do
    local parent = cur:match("^(.*)/[^/]+$")
    if not parent then
      break
    end
    if parent == "" then
      parent = "/"
    end
    if parent == cur then
      break
    end
    out[#out + 1] = parent
    cur = parent
  end
  return out
end

local function is_generic_name(name)
  return GENERIC_NAMES[(tostring(name or "")):lower():match("^%s*(.-)%s*$") or ""] == true
end

local function is_auto_window_label(label)
  local s = (tostring(label or "")):match("^%s*(.-)%s*$") or ""
  if s == "" then
    return true
  end
  if s:match("^Window%s+[%x]+$") then
    return true
  end
  return false
end

local function is_agent_proc(proc, label)
  local candidates = {}
  if type(proc) == "table" then
    if type(proc.foreground) == "table" then
      if type(proc.foreground.name) == "string" then
        candidates[#candidates + 1] = proc.foreground.name
      end
      if type(proc.foreground.command) == "string" then
        candidates[#candidates + 1] = proc.foreground.command
      elseif type(proc.foreground.command) == "table" and type(proc.foreground.command[1]) == "string" then
        candidates[#candidates + 1] = proc.foreground.command[1]
      end
    end
    if type(proc.name) == "string" then
      candidates[#candidates + 1] = proc.name
    end
  end
  if type(label) == "string" and label ~= "" then
    candidates[#candidates + 1] = label
  end
  for _, raw in ipairs(candidates) do
    local low = raw:lower()
    if KNOWN_AGENTS[low] then
      return true
    end
    local bn = low:match("([^/]+)$") or low
    if KNOWN_AGENTS[bn] then
      return true
    end
    for agent, _ in pairs(KNOWN_AGENTS) do
      if low:find(agent, 1, true) then
        return true
      end
    end
  end
  return false
end

local function block_info_for(block_id, label)
  local info = { cwd = nil, proc_name = "", is_agent = false }
  if not block_id or block_id == "" then
    return info
  end
  local proc = rex.block.call("com.superlogical.terminal", "process", { block_id = block_id })
  if type(proc) == "table" then
    if type(proc.foreground) == "table" then
      info.cwd = normalize_cwd(proc.foreground.cwd)
      if type(proc.foreground.name) == "string" then
        info.proc_name = proc.foreground.name
      end
    end
    info.is_agent = is_agent_proc(proc, label)
  else
    info.is_agent = is_agent_proc(nil, label)
  end
  if not info.cwd then
    local res = rex.block.call("com.superlogical.terminal", "pwd", { block_id = block_id })
    if type(res) == "table" then
      info.cwd = normalize_cwd(res.pwd)
    else
      info.cwd = normalize_cwd(res)
    end
  end
  return info
end

local function block_pwd(ctx)
  if not ctx or not ctx.block_id then
    return nil
  end
  return block_info_for(ctx.block_id, nil).cwd
end

local function build_generic_dirs(win_roots_by_id)
  local home = norm_path(os.getenv("HOME") or "")
  local generic = {
    [""] = true,
    ["/"] = true,
    ["/tmp"] = true,
    ["/private/tmp"] = true,
    ["~"] = true,
  }
  if home ~= "" then
    generic[home] = true
  end
  local anc_wins = {}
  for win_id, root in pairs(win_roots_by_id or {}) do
    local r = norm_path(expand_home(root))
    if r ~= "" and r ~= "/" and r ~= "~" then
      for _, anc in ipairs(strict_ancestors(r)) do
        if anc ~= "" and anc ~= "/" and anc ~= "~" then
          if not anc_wins[anc] then
            anc_wins[anc] = {}
          end
          anc_wins[anc][win_id] = true
        end
      end
    end
  end
  for anc, wins in pairs(anc_wins) do
    local cnt = 0
    for _ in pairs(wins) do
      cnt = cnt + 1
    end
    if cnt >= 2 then
      generic[anc] = true
    end
  end
  local stops = {}
  for d, _ in pairs(generic) do
    if d ~= "" and d ~= "/" then
      stops[#stops + 1] = d
    end
  end
  return generic, stops
end

local function probe_root(dir, stop_dirs, cache)
  local norm = norm_path(expand_home(dir))
  if norm == "" then
    return ""
  end
  if cache and cache[norm] ~= nil then
    return cache[norm]
  end
  local argv = { "sh", "-c", ROOT_PROBE_SCRIPT, "regroup-root", norm }
  for _, s in ipairs(stop_dirs or {}) do
    if s ~= "" and s ~= "/" then
      argv[#argv + 1] = s
    end
  end
  local r = rex.exec(argv, { timeout = 3 })
  local resolved = norm
  if r and r.ok and type(r.stdout) == "string" then
    local first_line = r.stdout:match("^([^\r\n]+)") or ""
    local found = first_line:match("^[^\t]+\t(.+)$")
    if found and found ~= "" then
      resolved = norm_path(found)
    end
  end
  if cache then
    cache[norm] = resolved
  end
  return resolved
end

local function run_ops(args, opts)
  local argv = { find_bin() }
  for _, a in ipairs(args) do
    argv[#argv + 1] = tostring(a)
  end
  local r, err = rex.exec(argv, { timeout = (opts and opts.timeout) or 15 })
  if r == nil then
    error("harness-ops failed to start: " .. tostring(err), 0)
  end
  return r
end

local function decode_json(text)
  if type(text) ~= "string" then
    return nil
  end
  local trimmed = text:match("^%s*(.-)%s*$")
  if trimmed == "" then
    return nil
  end
  local val = rex.json.decode(trimmed)
  return val
end

local function run_ops_json(args, allow_exit_err)
  local argv = {}
  for _, a in ipairs(args) do
    argv[#argv + 1] = a
  end
  argv[#argv + 1] = "--json"
  local r = run_ops(argv)
  local data = decode_json(r.stdout)
  if not r.ok and not allow_exit_err then
    local msg = (type(data) == "table" and data.error) or r.stderr:gsub("%s+$", "")
    if msg == "" then
      msg = r.stdout:gsub("%s+$", "")
    end
    if msg == "" then
      msg = "exit " .. tostring(r.code)
    end
    error(msg, 0)
  end
  return data, r
end

local function get_pane_context(ctx)
  local pid = require_pane_id(ctx)
  return run_ops_json({ "role", "status", "--pane", pid })
end

local function format_coord_item(c)
  local title = (c.name and c.name ~= "") and c.name or c.pane
  if c.lead then
    title = "★ " .. title
  end
  local tags = {}
  if c.same_folder then
    tags[#tags + 1] = "SAME FOLDER"
  end
  if c.lead then
    tags[#tags + 1] = "LEAD"
  end
  local detail = table.concat(tags, " · ")
  return {
    id = c.pane,
    title = title,
    subtitle = (c.project and c.project ~= "") and c.project or c.pane,
    detail = detail,
    icon = c.lead and "star" or "terminal",
  }
end

local function window_sibling_panes(ctx)
  local target_block = ctx and ctx.block_id
  if not target_block then
    return {}
  end
  local v = rex.session.view{}
  if type(v) ~= "table" or type(v.windows) ~= "table" then
    return {}
  end
  local norm_target = strip_block_prefix(target_block)
  for _, w in ipairs(v.windows) do
    local blocks = {}
    local contains = false
    for _, layer in ipairs(w.layers or {}) do
      for _, b in ipairs(layer.blocks or {}) do
        if b and b.block_id then
          if strip_block_prefix(b.block_id) == norm_target then
            contains = true
          elseif b.creator_name == "com.superlogical.terminal" then
            blocks[#blocks + 1] = pane_id_from_block(b.block_id)
          end
        end
      end
    end
    if contains then
      return blocks
    end
  end
  return {}
end

local function assign_role(ctx, role, extra)
  local pid = require_pane_id(ctx)
  local argv = { "role", role, "--pane", pid }
  local pwd = block_pwd(ctx)
  if pwd and (role == "lead" or role == "sub-coord" or role == "coord") then
    argv[#argv + 1] = "--project"
    argv[#argv + 1] = pwd
  end
  if extra then
    for _, a in ipairs(extra) do
      argv[#argv + 1] = a
    end
  end
  return run_ops_json(argv)
end

local function attach_with_picker(ctx, owner_id, sub_depth, notify)
  local pid = require_pane_id(ctx)
  local argv = { "role", "attach", pid, "--owner", owner_id }
  if sub_depth and sub_depth > 0 then
    argv[#argv + 1] = "--sub-depth"
    argv[#argv + 1] = tostring(sub_depth)
  end
  if notify then
    argv[#argv + 1] = "--notify"
  end
  return run_ops_json(argv)
end

local function focus_pane_or_notify(pane_id)
  local bid = block_id_from_pane(pane_id)
  if not bid then
    return { ok = false, message = "target pane is not in Rex: " .. tostring(pane_id) }
  end
  local _, err = rex.session.focus_block{ block_id = bid }
  if err ~= nil then
    error("focus_block failed: " .. tostring(err), 0)
  end
  return { focused = pane_id }
end

local function adopt_window(ctx)
  local pid = require_pane_id(ctx)
  local siblings = window_sibling_panes(ctx)
  if #siblings == 0 then
    return { owner = pid, adopted = {}, skipped = {}, message = "no sibling terminal blocks in window" }
  end
  return run_ops_json({
    "role", "adopt-batch",
    "--owner", pid,
    "--panes", table.concat(siblings, ","),
  })
end

local function toggle_auto_role(ctx)
  local pwd = block_pwd(ctx)
  local argv = { "role", "auto-role", "toggle" }
  if pwd then
    argv[#argv + 1] = "--space"
    argv[#argv + 1] = pwd
  end
  return run_ops_json(argv)
end

local function do_attach_folder(ctx)
  local pid = require_pane_id(ctx)
  local data, r = run_ops_json({ "role", "attach", pid, "--to", "same-folder" }, true)
  if r.ok then
    return data
  end
  if type(data) == "table" and data.code == "ambiguous" and type(data.candidates) == "table" and #data.candidates > 0 then
    local items = {}
    for _, c in ipairs(data.candidates) do
      items[#items + 1] = format_coord_item(c)
    end
    local picked = rex.ui.pick{
      title = "Multiple same-folder coordinators — choose one",
      placeholder = "Filter coordinators",
      items = items,
    }
    if picked == nil then
      return nil
    end
    return attach_with_picker(ctx, picked, 0, false)
  end
  local msg = (type(data) == "table" and data.error) or r.stderr:gsub("%s+$", "")
  error(msg ~= "" and msg or ("attach failed (exit " .. tostring(r.code) .. ")"), 0)
end

local function do_attach_pick(ctx)
  local pctx = get_pane_context(ctx)
  local coords = (pctx and pctx.all_coordinators) or {}
  if #coords == 0 then
    error("no active coordinators found", 0)
  end
  local items = {}
  for _, c in ipairs(coords) do
    items[#items + 1] = format_coord_item(c)
  end
  local owner = rex.ui.pick{
    title = "Attach pane to coordinator",
    placeholder = "Filter coordinators",
    items = items,
  }
  if owner == nil then
    return nil
  end
  local mode = rex.ui.pick{
    title = "Attach role",
    items = {
      { id = "worker", title = "Worker (leaf)", subtitle = "sub-depth 0, silent by default", icon = "terminal" },
      { id = "area-lead", title = "Area Lead", subtitle = "sub-depth 1, delegates to workers", icon = "star" },
      { id = "worker-notify", title = "Worker (leaf) + Notify", subtitle = "sub-depth 0, sends attach notice", icon = "link" },
    },
  }
  if mode == nil then
    return nil
  end
  local sub_depth = (mode == "area-lead") and 1 or 0
  local notify = (mode == "worker-notify")
  return attach_with_picker(ctx, owner, sub_depth, notify)
end

local function break_block_to_new_window(bid, window_label, allow_alone)
  if not bid or bid == "" then
    error("no focused Rex block", 0)
  end
  if not allow_alone then
    local norm_target = strip_block_prefix(bid)
    local v = rex.session.view{}
    if type(v) == "table" and type(v.windows) == "table" then
      for _, w in ipairs(v.windows) do
        local count = 0
        local has_target = false
        for _, layer in ipairs(w.layers or {}) do
          for _, b in ipairs(layer.blocks or {}) do
            if b and b.block_id then
              count = count + 1
              if strip_block_prefix(b.block_id) == norm_target then
                has_target = true
              end
            end
          end
        end
        if has_target and count <= 1 then
          error("block is already alone in its window", 0)
        end
      end
    end
  end
  local clean_label = (type(window_label) == "string") and (window_label:match("^%s*(.-)%s*$") or "") or ""
  local nw_args = {
    layout = rex.layout.block{
      flavor = "com.superlogical.terminal.shell",
      options = {
        shell = "none",
        command = { "sleep", "60" },
      },
    },
  }
  if clean_label ~= "" then
    nw_args.window_label = clean_label
  end
  local created, cerr = rex.session.new_window(nw_args)
  if created == nil then
    error("new_window failed: " .. tostring(cerr), 0)
  end
  local placeholder = created.block_ids and created.block_ids[1]
  if not placeholder then
    error("new_window returned no placeholder block", 0)
  end
  local _, merr = rex.session.move_block{
    block_id = bid,
    anchor_block_id = placeholder,
    direction = "horizontal",
    side = "after",
  }
  rex.call("block.close", { block_id = placeholder })
  if merr ~= nil then
    error("move_block failed: " .. tostring(merr), 0)
  end
  rex.session.focus_block{ block_id = bid }
  return {
    moved = pane_id_from_block(bid),
    window_id = created.window_id,
    block_id = bid,
    label = clean_label ~= "" and clean_label or nil,
  }
end

local function do_break_window(ctx, window_label)
  return break_block_to_new_window(ctx and ctx.block_id, window_label, false)
end

local function do_move_window(ctx)
  local bid = ctx and ctx.block_id
  if not bid or bid == "" then
    error("no focused Rex block", 0)
  end
  local norm_target = strip_block_prefix(bid)
  local v = rex.session.view{}
  if type(v) ~= "table" or type(v.windows) ~= "table" then
    error("could not inspect Rex session windows", 0)
  end
  local src_info = block_info_for(bid, nil)
  local win_entries = {}
  local raw_win_roots = {}
  for idx, w in ipairs(v.windows) do
    local contains = false
    local first_block = nil
    local first_term_block = nil
    local pane_count = 0
    local sample_label = ""
    for _, layer in ipairs(w.layers or {}) do
      for _, b in ipairs(layer.blocks or {}) do
        if b and b.block_id then
          pane_count = pane_count + 1
          if strip_block_prefix(b.block_id) == norm_target then
            contains = true
          else
            if not first_block then
              first_block = b.block_id
              sample_label = b.label or ""
            end
            if not first_term_block and b.creator_name == "com.superlogical.terminal" and b.label ~= SIDEBAR_LABEL then
              first_term_block = b.block_id
              if sample_label == "" then
                sample_label = b.label or ""
              end
            end
          end
        end
      end
    end
    if not contains and first_block then
      local cwd = first_term_block and block_info_for(first_term_block, sample_label).cwd or nil
      if cwd and cwd ~= "" then
        raw_win_roots[w.window_id] = norm_path(expand_home(cwd))
      end
      win_entries[#win_entries + 1] = {
        idx = idx,
        window_id = w.window_id,
        label = (w.label and w.label ~= "") and w.label or ("Window " .. tostring(idx)),
        first_block = first_block,
        sample_label = sample_label,
        pane_count = pane_count,
        cwd = cwd,
      }
    end
  end

  local generic_dirs, stop_dirs = build_generic_dirs(raw_win_roots)
  local probe_cache = {}
  local src_root = (src_info.cwd and src_info.cwd ~= "") and probe_root(src_info.cwd, stop_dirs, probe_cache) or ""
  local anchors = {}
  local win_items = {}
  for _, e in ipairs(win_entries) do
    local win_root = (e.cwd and e.cwd ~= "") and probe_root(e.cwd, stop_dirs, probe_cache) or ""
    local same_repo = (src_root ~= "" and win_root ~= "" and not generic_dirs[win_root]) and
      (src_root == win_root or src_root:sub(1, #win_root + 1) == win_root .. "/")
    anchors[e.window_id] = e.first_block
    local subtitle = (e.sample_label ~= "" and (e.sample_label .. " · ") or "") ..
      tostring(e.pane_count) .. " pane" .. (e.pane_count == 1 and "" or "s")
    if win_root ~= "" then
      subtitle = short_path(win_root) .. " · " .. subtitle
    end
    win_items[#win_items + 1] = {
      same_repo = same_repo,
      item = {
        id = e.window_id,
        title = e.label,
        subtitle = subtitle,
        detail = same_repo and "SAME REPO" or "",
        icon = same_repo and "folder" or "terminal",
      },
    }
  end
  table.sort(win_items, function(a, b)
    if a.same_repo ~= b.same_repo then
      return a.same_repo
    end
    return a.item.title:lower() < b.item.title:lower()
  end)

  local items = {
    { id = "__new__", title = "+ Move to New Window", subtitle = "Break this live block into its own tab", icon = "plus" },
  }
  for _, wi in ipairs(win_items) do
    items[#items + 1] = wi.item
  end

  local chosen = rex.ui.pick{
    title = "Move pane to window",
    placeholder = "Filter windows (or type new window name)",
    allow_other = true,
    items = items,
  }
  if chosen == nil then
    return nil
  end
  if type(chosen) == "table" then
    local typed = (tostring(chosen.text or "")):match("^%s*(.-)%s*$") or ""
    if typed == "" then
      return nil
    end
    return do_break_window(ctx, typed)
  end
  if chosen == "__new__" then
    return do_break_window(ctx, nil)
  end
  local dir = rex.ui.pick{
    title = "Placement in target window",
    items = {
      { id = "horizontal", title = "Split Right", subtitle = "Place beside the anchor block", icon = "terminal" },
      { id = "vertical", title = "Split Down", subtitle = "Place below the anchor block", icon = "terminal" },
    },
  }
  if dir == nil then
    return nil
  end
  local _, merr = rex.session.move_block{
    block_id = bid,
    anchor_block_id = anchors[chosen],
    direction = dir,
    side = "after",
  }
  if merr ~= nil then
    error("move_block failed: " .. tostring(merr), 0)
  end
  rex.session.focus_block{ block_id = bid }
  return { moved = pane_id_from_block(bid), window_id = chosen, direction = dir }
end

local function do_regroup(_ctx)
  local v = rex.session.view{}
  if type(v) ~= "table" or type(v.windows) ~= "table" then
    error("could not inspect Rex session windows", 0)
  end

  local lead_pane = ""
  local coords, cok = run_ops_json({ "coordinator", "status", "--all" }, true)
  if cok and type(coords) == "table" then
    for _, c in ipairs(coords) do
      if type(c) == "table" and c.lead and type(c.pane) == "string" then
        lead_pane = c.pane
        break
      end
    end
  end

  local windows = {}
  local all_blocks = {}
  local raw_win_roots = {}
  for idx, w in ipairs(v.windows) do
    local win_label = (w.label and w.label ~= "") and w.label or ("Window " .. tostring(idx))
    local entry = {
      window_id = w.window_id,
      label = win_label,
      label_lower = win_label:lower(),
      is_auto = is_auto_window_label(win_label),
      blocks = {},
      first_block = nil,
    }
    for _, layer in ipairs(w.layers or {}) do
      for _, b in ipairs(layer.blocks or {}) do
        if b and b.block_id and b.creator_name == "com.superlogical.terminal" and b.label ~= SIDEBAR_LABEL then
          if not entry.first_block then
            entry.first_block = b.block_id
          end
          local info = block_info_for(b.block_id, b.label)
          local rec = {
            block_id = b.block_id,
            pane_id = pane_id_from_block(b.block_id),
            label = (b.label and b.label ~= "") and b.label or (info.proc_name ~= "" and info.proc_name or "terminal"),
            cwd = info.cwd,
            proc_name = info.proc_name,
            is_agent = info.is_agent,
            window = entry,
          }
          entry.blocks[#entry.blocks + 1] = rec
          all_blocks[#all_blocks + 1] = rec
          if info.cwd and info.cwd ~= "" and not raw_win_roots[w.window_id] then
            raw_win_roots[w.window_id] = norm_path(expand_home(info.cwd))
          end
        end
      end
    end
    windows[#windows + 1] = entry
  end

  local init_generic, stop_dirs = build_generic_dirs(raw_win_roots)
  local probe_cache = {}
  local probed_win_roots = {}
  for _, rec in ipairs(all_blocks) do
    if rec.cwd and rec.cwd ~= "" then
      rec.raw_root = probe_root(rec.cwd, stop_dirs, probe_cache)
      if not probed_win_roots[rec.window.window_id] and rec.raw_root ~= "" then
        probed_win_roots[rec.window.window_id] = rec.raw_root
      end
    else
      rec.raw_root = ""
    end
  end
  local generic_dirs = build_generic_dirs(probed_win_roots)

  -- Window identity: majority root (only if >=2 panes agree or matches window label).
  local win_primary_root = {}
  local win_by_root = {}
  local win_roots_sorted = {}
  local win_by_name = {}
  for _, win in ipairs(windows) do
    local counts = {}
    local total = 0
    local unique_roots = 0
    local only_root = nil
    for _, rec in ipairs(win.blocks) do
      if rec.raw_root ~= "" and not generic_dirs[rec.raw_root] then
        if not counts[rec.raw_root] then
          unique_roots = unique_roots + 1
          only_root = rec.raw_root
        end
        counts[rec.raw_root] = (counts[rec.raw_root] or 0) + 1
        total = total + 1
      end
    end
    local primary = nil
    if unique_roots == 1 then
      local base_match = (not win.is_auto) and (not is_generic_name(win.label_lower)) and base_name(only_root):lower() == win.label_lower
      if total >= 2 or base_match then
        primary = only_root
      end
    elseif unique_roots > 1 then
      for cand, cnt in pairs(counts) do
        if cnt > total / 2 then
          primary = cand
          break
        end
      end
    end
    if primary then
      win_primary_root[win.window_id] = primary
      if not win_by_root[primary] then
        win_by_root[primary] = win
        win_roots_sorted[#win_roots_sorted + 1] = { root = primary, win = win }
      end
    end
    if not win.is_auto and not is_generic_name(win.label_lower) and not win_by_name[win.label_lower] then
      win_by_name[win.label_lower] = win
    end
  end
  table.sort(win_roots_sorted, function(a, b)
    return #a.root > #b.root
  end)

  local agent_moves = {}
  local shell_moves = {}
  for _, rec in ipairs(all_blocks) do
    if lead_pane == "" or rec.pane_id ~= lead_pane then
      local raw_root = rec.raw_root
      if raw_root ~= "" and not generic_dirs[raw_root] then
        -- Tier 2: longest existing-window prefix match when no window owns raw_root directly.
        local target_root = raw_root
        if not win_by_root[raw_root] then
          for _, entry in ipairs(win_roots_sorted) do
            if raw_root == entry.root or raw_root:sub(1, #entry.root + 1) == entry.root .. "/" then
              target_root = entry.root
              break
            end
          end
        end
        local src_win = rec.window
        local src_root = win_primary_root[src_win.window_id]
        if not (src_root and src_root == target_root) then
          local cand_name = base_name(target_root)
          local cand_lower = cand_name:lower()
          local dest_win = win_by_root[target_root]
          if not dest_win and not is_generic_name(cand_lower) then
            if not src_win.is_auto and src_win.label_lower == cand_lower then
              dest_win = src_win
            else
              dest_win = win_by_name[cand_lower]
            end
          end
          local move = nil
          if dest_win then
            if dest_win.window_id ~= src_win.window_id then
              move = {
                id = rec.block_id,
                rec = rec,
                target_root = target_root,
                dest_win = dest_win,
                create_new = false,
                new_label = "",
              }
            end
          elseif not is_generic_name(cand_lower) then
            if (src_win.is_auto or src_win.label_lower ~= cand_lower) and (#src_win.blocks > 1 or not init_generic[target_root]) then
              move = {
                id = rec.block_id,
                rec = rec,
                target_root = target_root,
                dest_win = nil,
                create_new = true,
                new_label = cand_name,
              }
            end
          end
          if move then
            if rec.is_agent then
              agent_moves[#agent_moves + 1] = move
            else
              shell_moves[#shell_moves + 1] = move
            end
          end
        end
      end
    end
  end

  local moves_by_id = {}
  local items = {}
  local function append_moves(list, preselect, is_shell)
    for _, m in ipairs(list) do
      moves_by_id[m.id] = m
      local dest_desc = m.create_new and ("+ " .. m.new_label) or m.dest_win.label
      local detail = m.create_new and (is_shell and "SHELL · + NEW" or "+ NEW WINDOW") or (is_shell and "SHELL · MOVE" or "MOVE")
      items[#items + 1] = {
        id = m.id,
        title = m.rec.label .. "  (" .. m.rec.window.label .. " → " .. dest_desc .. ")",
        subtitle = short_path(m.target_root),
        detail = detail,
        icon = m.create_new and "folder" or "terminal",
        selected = preselect,
      }
    end
  end
  append_moves(agent_moves, true, false)
  append_moves(shell_moves, false, true)

  if #items == 0 then
    return { moved = 0, message = "all panes already grouped by repo / folder" }
  end

  local chosen = rex.ui.pick{
    title = "Regroup Panes by Repo / Folder",
    placeholder = "Toggle moves (Cmd+Return to apply)",
    multiple = true,
    confirm = "Regroup",
    items = items,
  }
  if chosen == nil or #chosen == 0 then
    return { moved = 0 }
  end

  local created_by_root = {}
  local moved = 0
  for _, mid in ipairs(chosen) do
    local m = moves_by_id[mid]
    if m then
      if m.create_new then
        local existing_new = created_by_root[m.target_root]
        if existing_new then
          local _, merr = rex.session.move_block{
            block_id = m.rec.block_id,
            anchor_block_id = existing_new.anchor_block_id,
            direction = "horizontal",
            side = "after",
          }
          if merr == nil then
            moved = moved + 1
          end
        else
          local created = break_block_to_new_window(m.rec.block_id, m.new_label, true)
          created_by_root[m.target_root] = {
            window_id = created.window_id,
            anchor_block_id = m.rec.block_id,
          }
          moved = moved + 1
        end
      elseif m.dest_win and m.dest_win.first_block then
        local _, merr = rex.session.move_block{
          block_id = m.rec.block_id,
          anchor_block_id = m.dest_win.first_block,
          direction = "horizontal",
          side = "after",
        }
        if merr == nil then
          moved = moved + 1
        end
      end
    end
  end
  return { moved = moved, total = #chosen }
end

local function do_toggle_sidebar(ctx)
  local v = rex.session.view{}
  if type(v) ~= "table" or type(v.windows) ~= "table" or #v.windows == 0 then
    error("could not inspect Rex session windows", 0)
  end
  local target_block = ctx and ctx.block_id or ""
  local norm_target = strip_block_prefix(target_block)
  local active_win = nil
  for _, w in ipairs(v.windows) do
    for _, layer in ipairs(w.layers or {}) do
      for _, b in ipairs(layer.blocks or {}) do
        if b and b.block_id and strip_block_prefix(b.block_id) == norm_target then
          active_win = w
          break
        end
      end
      if active_win then
        break
      end
    end
    if active_win then
      break
    end
  end
  if not active_win then
    active_win = v.windows[1]
  end

  local anchor_id = nil
  for _, layer in ipairs(active_win.layers or {}) do
    if not anchor_id and type(layer.layout) == "table" and (layer.layout.id or layer.layout.split_id) then
      anchor_id = layer.layout.id or layer.layout.split_id
    end
    for _, b in ipairs(layer.blocks or {}) do
      if b and b.block_id then
        if b.label == SIDEBAR_LABEL then
          rex.call("block.close", { block_id = b.block_id })
          return { sidebar = "closed", block_id = b.block_id }
        end
        if not anchor_id then
          anchor_id = b.block_id
        end
      end
    end
  end
  if not anchor_id then
    anchor_id = (target_block ~= "") and target_block or nil
  end
  if not anchor_id then
    error("no anchor block found for sidebar split", 0)
  end

  local created, err = rex.session.new_split{
    anchor_id = anchor_id,
    direction = "horizontal",
    side = "after",
    ratio = 0.72,
    focus = true,
    layout = rex.layout.block{
      flavor = "com.superlogical.terminal.shell",
      options = {
        shell = "none",
        command = { find_bin(), "ui" },
      },
    },
  }
  if created == nil then
    error("new_split failed: " .. tostring(err), 0)
  end
  local new_bid = created.block_ids and created.block_ids[1]
  if new_bid then
    rex.session.set_block_label{ block_id = new_bid, label = SIDEBAR_LABEL }
  end
  return { sidebar = "opened", block_id = new_bid }
end

local registered = false

local function register_actions()
  if registered then
    return
  end
  registered = true
  rex.action{
    name = "termctl_role_menu",
    title = "Termctl: Role & Attach…",
    category = "Termctl",
    keywords = "termctl role attach promote coordinator sub-coord lead area-lead detach adopt auto-role",
    run = function(ctx, _args)
      local pctx = get_pane_context(ctx)
      local role_label = (pctx and pctx.role) or "none"
      local items = {
        { id = "lead", title = "Make Lead Meta-Coordinator", subtitle = "Global router (demotes previous lead)", icon = "star" },
        { id = "sub-coord", title = "Make Sub-Coordinator", subtitle = "Links under active Lead Meta-Coordinator", icon = "branch" },
        { id = "coord", title = "Make Standalone Coordinator", subtitle = "No parent, keeps global Lead slot free", icon = "terminal" },
        { id = "area-lead", title = "Make Area Lead", subtitle = "Attach with sub-depth 1 (same-folder or Lead)", icon = "person" },
        { id = "attach-folder", title = "Attach to Same-Folder Sub-Coordinator", subtitle = "Matches repo/git root automatically", icon = "folder" },
        { id = "attach-lead", title = "Attach to Lead Meta-Coordinator", subtitle = "Attach directly under global Lead", icon = "link" },
        { id = "attach-pick", title = "Attach to Coordinator…", subtitle = "Pick coordinator and worker/area-lead role", icon = "plus" },
        { id = "adopt-window", title = "Adopt All Agent Panes in Window", subtitle = "Attach unmanaged sibling terminals to this pane", icon = "package" },
        { id = "move-window", title = "Move Pane to Another Window…", subtitle = "Relocate this live block within the current session", icon = "terminal" },
        { id = "regroup", title = "Regroup Panes by Repo / Folder…", subtitle = "Group panes across windows using git/project roots", icon = "folder" },
        { id = "toggle-sidebar", title = "Toggle Sidebar (TUI)", subtitle = "Open or close right-side harness-ops ui split", icon = "code" },
        { id = "toggle-auto-role", title = "Toggle Auto-Role for Folder", subtitle = "Currently: " .. tostring(pctx and pctx.auto_role and pctx.auto_role.value or "on"), icon = "gear" },
      }
      if pctx and pctx.parent and pctx.parent ~= "" then
        items[#items + 1] = {
          id = "jump-parent",
          title = "Jump to Parent (" .. (pctx.parent_label or pctx.parent) .. ")",
          subtitle = pctx.parent,
          icon = "link",
        }
      end
      if role_label ~= "none" then
        items[#items + 1] = {
          id = "off",
          title = "Detach / Turn Off Role",
          subtitle = "Clears role (" .. role_label .. ") without closing pane",
          icon = "terminal",
        }
      end
      local choice = rex.ui.pick{
        title = "Termctl Role (" .. role_label .. ")",
        placeholder = "Choose role or attach action",
        items = items,
      }
      if choice == nil then
        return nil
      end
      if choice == "lead" or choice == "sub-coord" or choice == "coord" or choice == "area-lead" or choice == "off" then
        return assign_role(ctx, choice)
      elseif choice == "attach-folder" then
        return do_attach_folder(ctx)
      elseif choice == "attach-lead" then
        return run_ops_json({ "role", "attach", require_pane_id(ctx), "--to", "lead" })
      elseif choice == "attach-pick" then
        return do_attach_pick(ctx)
      elseif choice == "adopt-window" then
        return adopt_window(ctx)
      elseif choice == "move-window" then
        return do_move_window(ctx)
      elseif choice == "regroup" then
        return do_regroup(ctx)
      elseif choice == "toggle-sidebar" then
        return do_toggle_sidebar(ctx)
      elseif choice == "toggle-auto-role" then
        return toggle_auto_role(ctx)
      elseif choice == "jump-parent" then
        return focus_pane_or_notify(pctx.parent)
      end
      return nil
    end,
  }

  rex.action{
    name = "termctl_make_lead",
    title = "Termctl: Make Lead Meta-Coordinator",
    category = "Termctl",
    keywords = "termctl lead meta coordinator promote router",
    run = function(ctx, _args)
      return assign_role(ctx, "lead")
    end,
  }

  rex.action{
    name = "termctl_make_sub_coord",
    title = "Termctl: Make Sub-Coordinator (Under Lead)",
    category = "Termctl",
    keywords = "termctl sub-coord sub coordinator promote",
    run = function(ctx, _args)
      return assign_role(ctx, "sub-coord")
    end,
  }

  rex.action{
    name = "termctl_make_coord",
    title = "Termctl: Make Standalone Coordinator",
    category = "Termctl",
    keywords = "termctl standalone coordinator promote",
    run = function(ctx, _args)
      return assign_role(ctx, "coord")
    end,
  }

  rex.action{
    name = "termctl_make_area_lead",
    title = "Termctl: Make Area Lead (Same-Folder / Lead)",
    category = "Termctl",
    keywords = "termctl area lead sub-depth promote attach",
    run = function(ctx, _args)
      return assign_role(ctx, "area-lead")
    end,
  }

  rex.action{
    name = "termctl_attach_folder",
    title = "Termctl: Attach to Same-Folder Sub-Coordinator",
    category = "Termctl",
    keywords = "termctl attach folder repo sub-coord",
    run = function(ctx, _args)
      return do_attach_folder(ctx)
    end,
  }

  rex.action{
    name = "termctl_attach_lead",
    title = "Termctl: Attach to Lead Meta-Coordinator",
    category = "Termctl",
    keywords = "termctl attach lead meta coordinator",
    run = function(ctx, _args)
      return run_ops_json({ "role", "attach", require_pane_id(ctx), "--to", "lead" })
    end,
  }

  rex.action{
    name = "termctl_attach_pick",
    title = "Termctl: Attach to Coordinator…",
    category = "Termctl",
    keywords = "termctl attach pick coordinator worker area-lead",
    run = function(ctx, _args)
      return do_attach_pick(ctx)
    end,
  }

  rex.action{
    name = "termctl_role_off",
    title = "Termctl: Detach / Turn Off Role",
    category = "Termctl",
    keywords = "termctl role off detach clear coordinator",
    run = function(ctx, _args)
      return assign_role(ctx, "off")
    end,
  }

  rex.action{
    name = "termctl_adopt_window",
    title = "Termctl: Adopt All Agent Panes in Window",
    category = "Termctl",
    keywords = "termctl adopt batch window agents team",
    run = function(ctx, _args)
      return adopt_window(ctx)
    end,
  }

  rex.action{
    name = "termctl_toggle_auto_role",
    title = "Termctl: Toggle Auto-Role for Folder",
    category = "Termctl",
    keywords = "termctl auto-role toggle folder space",
    run = function(ctx, _args)
      return toggle_auto_role(ctx)
    end,
  }

  rex.action{
    name = "termctl_jump_parent",
    title = "Termctl: Jump to Parent Coordinator",
    category = "Termctl",
    keywords = "termctl jump parent coordinator supervisor",
    run = function(ctx, _args)
      local pctx = get_pane_context(ctx)
      if not pctx or not pctx.parent or pctx.parent == "" then
        error("focused block has no parent coordinator", 0)
      end
      return focus_pane_or_notify(pctx.parent)
    end,
  }

  rex.action{
    name = "termctl_jump_lead",
    title = "Termctl: Jump to Lead Meta-Coordinator",
    category = "Termctl",
    keywords = "termctl jump lead meta coordinator",
    run = function(ctx, _args)
      local pctx = get_pane_context(ctx)
      if not pctx or not pctx.lead_pane or pctx.lead_pane == "" then
        error("no active lead meta-coordinator found", 0)
      end
      return focus_pane_or_notify(pctx.lead_pane)
    end,
  }

  rex.action{
    name = "termctl_fleet",
    title = "Termctl: Jump to Fleet Pane / Coordinator…",
    category = "Termctl",
    keywords = "termctl fleet jump coordinators scopes",
    run = function(ctx, _args)
      local coords = run_ops_json({ "coordinator", "status", "--all" }) or {}
      local items = {}
      for _, c in ipairs(coords) do
        items[#items + 1] = format_coord_item(c)
      end
      if #items == 0 then
        error("no active coordinators", 0)
      end
      local picked = rex.ui.pick{
        title = "Jump to coordinator",
        placeholder = "Filter coordinators",
        items = items,
      }
      if picked == nil then
        return nil
      end
      return focus_pane_or_notify(picked)
    end,
  }

  rex.action{
    name = "termctl_inbox",
    title = "Termctl: Triage Inbox & Dialogs…",
    category = "Termctl",
    keywords = "termctl inbox triage ask reply approve deny dialog",
    run = function(_ctx, _args)
      local list = run_ops_json({ "inbox", "ls", "--pending" }) or {}
      if type(list) ~= "table" or #list == 0 then
        return { message = "inbox clear" }
      end
      local by_id = {}
      local items = {}
      for _, it in ipairs(list) do
        by_id[it.id] = it
        local is_dlg = (it.source == "dialog" and type(it.dialog) == "table")
        items[#items + 1] = {
          id = it.id,
          title = (is_dlg and "⚠ " or "") .. (it.title or it.id),
          subtitle = it.summary or it.pane or "",
          detail = is_dlg and "DIALOG" or tostring(it.risk or ""),
          icon = (is_dlg or it.risk == "high") and "star" or "document",
        }
      end
      local id = rex.ui.pick{
        title = "Pending Inbox & Dialogs",
        placeholder = "Filter items",
        items = items,
      }
      if id == nil then
        return nil
      end
      local item = by_id[id]
      if item and item.source == "dialog" and type(item.dialog) == "table" then
        local opts = item.dialog.options or {}
        local opt_by_id = {}
        local dlg_items = {}
        for i, opt in ipairs(opts) do
          local oid = "opt:" .. tostring(i)
          local label = (type(opt) == "table" and (opt.label or opt.text)) or tostring(opt)
          local is_persist = (type(opt) == "table" and opt.persist == true)
          opt_by_id[oid] = { index = (type(opt) == "table" and opt.index) or i, label = label, persist = is_persist }
          dlg_items[#dlg_items + 1] = {
            id = oid,
            title = tostring(i) .. ". " .. tostring(label),
            subtitle = is_persist and "Widens permission (--persist)" or "Answer dialog once",
            detail = is_persist and "PERSIST" or "",
            icon = is_persist and "star" or "terminal",
          }
        end
        dlg_items[#dlg_items + 1] = { id = "deny", title = "Deny / Cancel Dialog", subtitle = item.pane, icon = "gear" }
        local pick = rex.ui.pick{
          title = "Dialog on " .. tostring(item.pane),
          items = dlg_items,
        }
        if pick == nil then
          return nil
        end
        if pick == "deny" then
          local r = run_ops({ "inbox", "deny", item.pane, "--expect", item.dialog.fingerprint })
          if not r.ok then
            error(r.stderr:gsub("%s+$", ""), 0)
          end
          return { denied = item.pane }
        end
        local sel = opt_by_id[pick]
        local argv = { "inbox", "answer", item.pane, tostring(sel.index), "--expect", item.dialog.fingerprint }
        if sel.persist then
          local confirm = rex.ui.pick{
            title = "Allow persistent permission?",
            items = {
              { id = "yes", title = "Yes — allow with --persist", icon = "star" },
              { id = "no", title = "Cancel", icon = "gear" },
            },
          }
          if confirm ~= "yes" then
            return nil
          end
          argv[#argv + 1] = "--persist"
        end
        local r = run_ops(argv)
        if not r.ok then
          error(r.stderr:gsub("%s+$", ""), 0)
        end
        return { answered = item.pane, choice = sel.index }
      end

      local act_items = {}
      local ask_opts = (item and type(item.ask) == "table" and item.ask.options) or {}
      local ask_opt_labels = {}
      for i, opt in ipairs(ask_opts) do
        local label = (type(opt) == "table" and opt.label) or tostring(opt)
        local aid = "pick:" .. tostring(i)
        ask_opt_labels[aid] = label
        act_items[#act_items + 1] = {
          id = aid,
          title = "Pick: " .. tostring(label),
          subtitle = (type(opt) == "table" and opt.description) or "",
          icon = "star",
        }
      end
      act_items[#act_items + 1] = { id = "approve", title = "Approve", icon = "star" }
      act_items[#act_items + 1] = { id = "reject", title = "Reject", icon = "terminal" }
      act_items[#act_items + 1] = { id = "reply", title = "Reply with text…", icon = "document" }
      act_items[#act_items + 1] = { id = "dismiss", title = "Dismiss", icon = "gear" }
      local act = rex.ui.pick{
        title = "Action for " .. id,
        items = act_items,
      }
      if act == nil then
        return nil
      end
      if ask_opt_labels[act] then
        return run_ops_json({ "inbox", "reply", id, "--pick", ask_opt_labels[act] })
      elseif act == "approve" then
        return run_ops_json({ "inbox", "reply", id, "--approve" })
      elseif act == "reject" then
        return run_ops_json({ "inbox", "reply", id, "--reject" })
      elseif act == "dismiss" then
        return run_ops_json({ "inbox", "dismiss", id })
      elseif act == "reply" then
        local text = rex.ui.input{
          title = "Reply to " .. id,
          placeholder = "Enter reply",
          confirm = "Send reply",
        }
        if text == nil then
          return nil
        end
        return run_ops_json({ "inbox", "reply", id, "--text", text })
      end
      return nil
    end,
  }

  rex.action{
    name = "termctl_gc",
    title = "Termctl: Run State GC",
    category = "Termctl",
    keywords = "termctl gc cleanup prune dead state",
    run = function(_ctx, _args)
      return run_ops_json({ "state", "gc" })
    end,
  }

  rex.action{
    name = "termctl_move_window",
    title = "Termctl: Move Pane to Another Window…",
    category = "Termctl",
    keywords = "termctl move pane panel block window tab transfer relocate",
    run = function(ctx, _args)
      return do_move_window(ctx)
    end,
  }

  rex.action{
    name = "termctl_break_window",
    title = "Termctl: Move Pane to New Window",
    category = "Termctl",
    keywords = "termctl move break new window tab pane block",
    run = function(ctx, _args)
      return do_break_window(ctx)
    end,
  }

  rex.action{
    name = "termctl_regroup",
    title = "Termctl: Regroup Panes by Repo / Folder…",
    category = "Termctl",
    keywords = "termctl regroup organize group window windows pwd repo folder git worktree cleanup",
    run = function(ctx, _args)
      return do_regroup(ctx)
    end,
  }

  rex.action{
    name = "termctl_toggle_sidebar",
    title = "Termctl: Toggle Sidebar (TUI)",
    category = "Termctl",
    keywords = "termctl sidebar tui ui panel inbox router dock toggle",
    run = function(ctx, _args)
      return do_toggle_sidebar(ctx)
    end,
  }
end

function M.setup(opts)
  if type(opts) == "table" and opts.bin then
    cfg.bin = opts.bin
  end
  register_actions()
  return M
end

function M.bind_defaults()
  rex.bind("alt+cmd+r", "termctl_role_menu")
  rex.bind("alt+cmd+i", "termctl_inbox")
  rex.bind("alt+cmd+g", "termctl_fleet")
  rex.bind("alt+cmd+s", "termctl_toggle_sidebar")
  return M
end

-- Auto-register all actions when required directly.
register_actions()

return M
