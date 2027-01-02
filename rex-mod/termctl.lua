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

local function block_pwd(ctx)
  if not ctx or not ctx.block_id then
    return nil
  end
  local proc = rex.block.call("com.superlogical.terminal", "process", { block_id = ctx.block_id })
  if type(proc) == "table" and type(proc.foreground) == "table" then
    local cwd = normalize_cwd(proc.foreground.cwd)
    if cwd then
      return cwd
    end
  end
  local res = rex.block.call("com.superlogical.terminal", "pwd", { block_id = ctx.block_id })
  if type(res) == "table" then
    return normalize_cwd(res.pwd)
  end
  return normalize_cwd(res)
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

local function do_break_window(ctx)
  local bid = ctx and ctx.block_id
  if not bid or bid == "" then
    error("no focused Rex block", 0)
  end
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
  local created, cerr = rex.session.new_window{
    layout = rex.layout.block{
      flavor = "com.superlogical.terminal.shell",
      options = {
        shell = "none",
        command = { "sleep", "60" },
      },
    },
  }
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
  return { moved = pane_id_from_block(bid), window_id = created.window_id }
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
  local items = {
    { id = "__new__", title = "+ Move to New Window", subtitle = "Break this live block into its own tab", icon = "plus" },
  }
  local anchors = {}
  for idx, w in ipairs(v.windows) do
    local contains = false
    local first_block = nil
    local pane_count = 0
    local sample_label = ""
    for _, layer in ipairs(w.layers or {}) do
      for _, b in ipairs(layer.blocks or {}) do
        if b and b.block_id then
          pane_count = pane_count + 1
          if strip_block_prefix(b.block_id) == norm_target then
            contains = true
          elseif not first_block then
            first_block = b.block_id
            sample_label = b.label or ""
          end
        end
      end
    end
    if not contains and first_block then
      local title = (w.label and w.label ~= "") and w.label or ("Window " .. tostring(idx))
      anchors[w.window_id] = first_block
      items[#items + 1] = {
        id = w.window_id,
        title = title,
        subtitle = (sample_label ~= "" and (sample_label .. " · ") or "") .. tostring(pane_count) .. " pane" .. (pane_count == 1 and "" or "s"),
        icon = "terminal",
      }
    end
  end
  local chosen = rex.ui.pick{
    title = "Move pane to window",
    placeholder = "Filter windows",
    items = items,
  }
  if chosen == nil then
    return nil
  end
  if chosen == "__new__" then
    return do_break_window(ctx)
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
  return M
end

-- Auto-register all actions when required directly.
register_actions()

return M
