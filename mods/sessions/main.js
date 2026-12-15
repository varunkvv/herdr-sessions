// Sessions: every agent conversation this space has had, for as long as the
// agent keeps it. Type to filter, ↑/↓ to pick, Enter to resume it in a new tab
// (or jump to it if it is already open), Cmd+Enter to resume it beside the
// focused pane (Ctrl+S too), Tab to switch between this space and all spaces,
// Esc to leave. Cursor editor chats are listed read-only: the CLI can't resume them.
//
// The agents' own transcript stores are read by a small helper
// (bin/herdr-sessions, built by install.sh), which caches a summary per file.

import { View, div, svg, image } from "gpui-kit";
import { v_flex, h_flex, InputState, Input, ScrollHandle } from "gpui-base";
import {
  exec, appHome, home, checking, spaces, panes, terminals, focused, knownAgents, run,
  theme, props, closeOverlay, shared, notify, nextCommand,
} from "herdr";

const HELPER = "mods/sessions/bin/herdr-sessions";
const MARK = { ansi6: "#22a99a", ansi3: "#e3814f", ansi4: "#5b8def", ansi5: "#8b7cf6", ansi2: "#3fae6a", ansi1: "#d9649a" };
const AGENT_KEY = { claude: "claude", codex: "codex", pi: "pi", cursor: "cursor" };
const AGENT_NAME = { claude: "Claude Code", codex: "Codex", pi: "Pi", cursor: "Cursor" };

// ---- data ---------------------------------------------------------------------

// The folders a space is working in: where its terminals are now, as the app
// names spaces. Not the folder the space was made in, nor where a shell first
// started: both go stale once you cd elsewhere. The helper adds each repo's
// other worktrees.
function rootsOf(space) {
  const tabs = new Set(space.tabs.map((t) => t.id));
  const dirs = new Set();
  for (const p of panes()) if (tabs.has(p.tab) && p.cwd) dirs.add(p.cwd);
  for (const t of terminals()) {
    if (t.labels?.["herdr.space"] === space.id && t.state === "live" && t.foreground?.cwd) dirs.add(t.foreground.cwd);
  }
  if (!dirs.size && space.folder) dirs.add(space.folder); // nothing running yet
  return [...dirs];
}

// Cursor processes in Herdr terminals. The helper asks which chat each has
// open; Cursor records nothing else that ties a process to a chat.
function cursorPids() {
  return terminals()
    .filter((t) => t.state === "live" && t.foreground?.pid &&
      (t.program?.key === "cursor" || /(^|\/)(cursor-)?agent$/.test(t.foreground.argv?.[0] ?? "")))
    .map((t) => t.foreground.pid);
}

// Same rule as the helper: a folder claims itself and what's beneath it,
// except home, which only claims itself.
function claims(root, cwd, home) {
  return cwd === root || (root !== home && root !== "/" && cwd.startsWith(root + "/"));
}

function tilde(p, home) {
  return p === home || p.startsWith(home + "/") ? "~" + p.slice(home.length) : p;
}

// ---- time ---------------------------------------------------------------------

const DAY = 86400000;
function dayStart(ms) { const d = new Date(ms); d.setHours(0, 0, 0, 0); return d.getTime(); }
function group(ms, now) {
  const days = Math.round((dayStart(now) - dayStart(ms)) / DAY);
  if (days <= 0) return "Today";
  if (days === 1) return "Yesterday";
  if (days < 7) return "This week";
  if (days < 14) return "Last week";
  return "Earlier";
}
const WEEKDAY = ["Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"];
const MONTH = ["Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"];
const hhmm = (d) => `${String(d.getHours()).padStart(2, "0")}:${String(d.getMinutes()).padStart(2, "0")}`;
function ago(ms, now) {
  const m = Math.floor((now - ms) / 60000);
  if (m < 1) return "now";
  if (m < 60) return `${m}m ago`;
  const h = Math.floor(m / 60);
  if (h < 24) return `${h}h ago`;
  const d = Math.floor(h / 24);
  return d === 1 ? "yesterday" : `${d} days ago`;
}
function when(ms, now) {
  const d = new Date(ms);
  switch (group(ms, now)) {
    case "Today": return ago(ms, now);
    case "Yesterday": return hhmm(d);
    case "This week": return `${WEEKDAY[d.getDay()]} ${hhmm(d)}`;
    default: return `${MONTH[d.getMonth()]} ${d.getDate()}`;
  }
}
function stamp(ms) {
  const d = new Date(ms);
  return `${WEEKDAY[d.getDay()]} ${MONTH[d.getMonth()]} ${d.getDate()}, ${hhmm(d)}`;
}

// ---- view ---------------------------------------------------------------------

export default class Sessions extends View {
  init(_props, cx) {
    this.home = home();
    this.all = false;
    this.data = { space: null, all: null }; // helper output per scope
    this.error = null;
    this.filter = "";
    this.at = 0;
    this.programs = {};
    this.space = spaces().find((s) => s.id === focused()?.space) ?? spaces().find((s) => s.active) ?? null;

    this.input = InputState.new({ placeholder: "Filter by title, prompt, branch or folder…" });
    this.input.on("change", (_e, cx) => {
      this.filter = this.input.value();
      this.at = 0;
      this.scroll.scroll_to_item(0);
      cx.notify();
    });
    this.input.on("submit", (e, cx) => this.open(this.rows().items[this.at], e.secondary ? "split" : "tab"));
    this.input.focus();
    cx.timer.after(600, () => this.input.focus());
    this.handle = cx.focus_handle();
    this.scroll = ScrollHandle.new();

    if (checking()) return;
    cx.spawn(async (cx) => {
      try {
        for (const p of await knownAgents()) this.programs[p.key] = p;
      } catch {}
      cx.notify();
    });
    this.load(false, cx);
    // Keys bound to this mod in keys.json ("mod:sessions": {"ctrl-s":
    // "sessions.split"}) arrive here, even while the filter field has focus.
    cx.spawn(async (cx) => {
      for (;;) {
        const c = await nextCommand();
        if (c === "split" || c === "sessions.split") this.open(this.rows().items[this.at], "split");
        cx.notify();
      }
    });
  }

  load(all, cx) {
    const key = all ? "all" : "space";
    if (this.data[key]) return;
    if (!all && this.space?.machine) {
      this.data.space = { sessions: [], remote: true };
      return;
    }
    const args = ["list"];
    if (all) args.push("--all");
    else for (const r of rootsOf(this.space ?? { id: "", tabs: [], folder: "" })) args.push("--root", r);
    for (const pid of cursorPids()) args.push("--live-pid", String(pid));
    cx.spawn(async (cx) => {
      try {
        const r = await exec(`${appHome()}/${HELPER}`, args, { timeout: 120000 });
        if (r.code !== 0) throw new Error(r.stderr.trim() || `exit ${r.code}`);
        this.data[key] = JSON.parse(r.stdout);
      } catch (e) {
        this.error = String(e?.message ?? e);
      }
      cx.notify();
    });
  }

  close() {
    closeOverlay(props().overlay);
  }

  // Sessions after the filter, grouped by day, plus which terminal (if any)
  // runs each one right now.
  rows() {
    const d = this.data[this.all ? "all" : "space"];
    if (!d) return { loading: true, items: [], lines: [] };
    const now = Date.now();
    const terms = this.filter.toLowerCase().split(/\s+/).filter(Boolean);
    const byPid = new Map();
    const live = terminals().filter((t) => t.state === "live" && t.foreground);
    for (const t of live) byPid.set(t.foreground.pid, t.address);
    const owners = this.all ? spaces().filter((s) => !s.machine).map((s) => ({ s, roots: rootsOf(s) })) : [];

    const items = [];
    const lines = []; // headers and items, in display order
    let last = null;
    for (const s of d.sessions) {
      const hay = [s.title, s.first, s.last, s.branch, s.cwd, AGENT_NAME[s.agent]].join("\u0000").toLowerCase();
      if (!terms.every((t) => hay.includes(t))) continue;
      const updated = Date.parse(s.updated);
      const g = group(updated, now);
      if (g !== last) { lines.push({ head: g }); last = g; }
      const item = {
        s, updated,
        name: s.title || s.first || "Untitled session",
        terminal: (s.pid && byPid.get(s.pid)) ??
          live.find((t) => (t.foreground.argv ?? []).some((a) => a === s.id || a === s.path))?.address ?? null,
        owner: this.owner(owners, s.cwd),
      };
      items.push(item);
      lines.push({ item, index: items.length - 1 });
    }
    return { items, lines, retention: d.retention, remote: d.remote };
  }

  // The space working closest to a folder: the one whose matching folder is
  // the most specific, so a space on ~/code doesn't claim ~/code/app's work.
  owner(owners, cwd) {
    let best = null, depth = -1;
    for (const o of owners) {
      for (const r of o.roots) {
        if (r.length > depth && claims(r, cwd, this.home)) { best = o.s; depth = r.length; }
      }
    }
    return best;
  }

  open(item, how) {
    if (!item || this.opened) return; // Ctrl+S can arrive both as a key and as a command

    const s = item.s;
    if (s.readonly) {
      return notify({ title: "This is a Cursor editor chat", body: "Sessions can show it, but the Cursor CLI can't resume it. Open it from the Cursor editor.", level: "info" });
    }
    this.opened = true;
    this.close();
    if (item.terminal) return run("agent.focus", { terminal: item.terminal });
    const name = item.name.length > 32 ? item.name.slice(0, 31).trimEnd() + "…" : item.name;
    if (how === "split") return run("terminal.open", { argv: s.resume, folder: s.cwd, place: "right", name });
    const space = this.all ? item.owner : this.space;
    if (space) run("tab.new", { space: space.id, folder: s.cwd, argv: s.resume, name });
    else run("space.new", { folder: s.cwd, argv: s.resume, tab: name });
  }

  toggle(cx) {
    this.all = !this.all;
    this.at = 0;
    this.scroll.scroll_to_item(0);
    this.load(this.all, cx);
    cx.notify();
  }

  // ---- drawing ----

  icon(agent, size) {
    const p = this.programs[AGENT_KEY[agent]];
    const t = theme();
    const tile = h_flex().size(size + 10).flex_none().rounded(6).items_center().justify_center().bg(p?.tile ?? t.raised);
    if (!p?.icon) return tile.child(div().text_size(10).text_color(t.muted).child(agent[0].toUpperCase()));
    return tile.child(p.tint ? svg(p.icon).size(size).text_color(p.color ?? "#ffffff") : image(p.icon).w(size).h(size));
  }

  spaceChip(space) {
    const t = theme();
    const c = shared("space.colors")?.[space.id];
    const color = !c ? t.dim : c.startsWith("#") ? c : (MARK[c] ?? t[c] ?? t.dim);
    return h_flex().gap(5).items_center().flex_none()
      .child(div().size(7).rounded(4).bg(color))
      .child(div().text_size(11).text_color(t.muted).child(space.name));
  }

  row(item, on) {
    const t = theme();
    const s = item.s;
    const meta = [];
    if (s.branch) meta.push(s.branch);
    meta.push(s.cwd ? tilde(s.cwd, this.home) : "no folder");
    meta.push(`${s.turns} prompt${s.turns === 1 ? "" : "s"}`);
    return h_flex()
      .id(`ss-${s.agent}-${s.id}`)
      .mx(4).px(10).h(48).flex_none()
      .gap(12).items_center()
      .rounded(8)
      .cursor_pointer()
      .when(on, (el) => el.bg(t.selected ?? t.hover))
      .hover((el) => el.bg(t.hover))
      .on_click((e, cx) => {
        if (item === this.rows().items[this.at] || e.click_count > 1) return this.open(item, e.modifiers.platform ? "split" : "tab");
        this.at = this.rows().items.indexOf(item);
        cx.notify();
      })
      .child(this.icon(s.agent, 14))
      .child(
        v_flex().flex_1().min_w(0).gap(2)
          .child(div().truncate().text_size(13).text_color(t.foreground).when(on, (d) => d.font_semibold()).child(item.name))
          .child(div().truncate().text_size(11).text_color(t.dim).child(meta.join("  ·  "))),
      )
      .when(this.all && item.owner, (el) => el.child(this.spaceChip(item.owner)))
      .child(
        v_flex().flex_none().items_end().gap(2)
          .child(div().text_size(11).text_color(t.dim).child(when(item.updated, Date.now())))
          .when(item.terminal, (el) => el.child(
            h_flex().gap(4).items_center()
              .child(div().size(6).rounded(3).bg(t.working))
              .child(div().text_size(10.5).text_color(t.working).child("open"))))
          .when(!!s.readonly, (el) => el.child(div().text_size(10.5).text_color(t.dim).child("read-only"))),
      );
  }

  detail(item) {
    const t = theme();
    const s = item.s;
    const field = (k, v) => !v ? null : h_flex().gap(10).text_size(12)
      .child(div().w(64).flex_none().text_color(t.dim).child(k))
      .child(div().flex_1().min_w(0).truncate().text_color(t.foreground).child(v));
    const quote = (title, text) => !text ? null : v_flex().gap(6)
      .child(div().text_size(10.5).font_semibold().text_color(t.dim).child(title))
      .child(div().p(10).rounded(8).bg(t.raised).text_size(12).line_height("18px").text_color(t.muted).whitespace_normal()
        .child(text.length > 420 ? text.slice(0, 419).trimEnd() + "…" : text));
    return v_flex().gap(14).min_w(0)
      .child(h_flex().gap(10).items_center()
        .child(this.icon(s.agent, 16))
        .child(div().flex_1().min_w(0).text_size(14).font_semibold().text_color(t.foreground).whitespace_normal()
          .child(item.name.length > 140 ? item.name.slice(0, 139).trimEnd() + "…" : item.name)))
      .when(item.terminal, (el) => el.child(
        h_flex().px(10).py(7).gap(8).rounded(8).items_center().bg(t.raised)
          .child(div().size(7).rounded(4).bg(t.working))
          .child(div().text_size(12).text_color(t.foreground).child("Open right now. Enter takes you to it."))))
      .when(!!s.readonly, (el) => el.child(
        div().px(10).py(7).rounded(8).bg(t.raised).text_size(12).line_height("18px").text_color(t.muted).whitespace_normal()
          .child("A Cursor editor chat. Read-only here: the Cursor CLI can't resume it.")))
      .child(v_flex().gap(6).children([
        field("Agent", s.readonly ? "Cursor editor" : (AGENT_NAME[s.agent] ?? s.agent)),
        field("Folder", s.cwd ? tilde(s.cwd, this.home) : "no folder"),
        field("Branch", s.branch),
        field("Started", Date.parse(s.started) > 0 ? stamp(Date.parse(s.started)) : null),
        field("Active", ago(item.updated, Date.now())),
        field("Prompts", String(s.turns)),
      ].filter(Boolean)))
      .children([
        s.first !== item.name || item.name.length > 140 ? quote("FIRST PROMPT", s.first) : null,
        s.last !== s.first ? quote("LATEST PROMPT", s.last) : null,
      ].filter(Boolean));
  }

  empty(t, r) {
    let title = "No sessions here yet";
    let body = "Sessions from Claude Code, Codex, Pi and Cursor started in this space's folders show up here.";
    if (this.error) {
      title = "Couldn't read sessions";
      body = /ENOENT|not found|No such file|cannot start|spawn/i.test(this.error)
        ? "The helper isn't installed. Run install.sh from the herdr-sessions repo."
        : this.error;
    } else if (r.remote) {
      title = "This space is on another machine";
      body = "Sessions only reads this computer's history for now. Tab shows every space here.";
    } else if (this.filter) {
      title = `Nothing matches “${this.filter}”`;
      body = this.all ? "Esc clears the filter." : "Tab searches every space.";
    } else if (this.all) {
      title = "No agent sessions found";
    }
    return v_flex().flex_1().items_center().justify_center().gap(6).px(40)
      .child(div().text_size(13).font_semibold().text_color(t.foreground).child(title))
      .child(div().text_size(12).text_color(t.dim).whitespace_normal().child(body));
  }

  render() {
    const t = theme();
    const r = this.rows();
    this.at = Math.max(0, Math.min(this.at, r.items.length - 1));
    const sel = r.items[this.at];

    const seg = (label, on) => div().id(`ss-seg-${label}`).px(10).py(4).rounded(6).text_size(12).cursor_pointer()
      .text_color(on ? t.foreground : t.dim)
      .when(on, (el) => el.bg(t.background).shadow_sm())
      .hover((el) => el.text_color(t.foreground))
      .on_click((_e, cx) => { if (!on) this.toggle(cx); })
      .child(label);

    const key = (k, what) => h_flex().gap(5).items_center()
      .child(div().px(5).py(1).rounded(4).bg(t.raised).text_size(10.5).text_color(t.muted).child(k))
      .child(div().text_size(11).text_color(t.dim).child(what));

    const list = r.loading
      ? v_flex().flex_1().items_center().justify_center().gap(10)
        .child(svg("mods/workspace-chrome/spinner.svg").size(16).text_color(t.dim).spin(900))
        .child(div().text_size(12).text_color(t.dim).child("Reading sessions…"))
      : r.items.length === 0
        ? this.empty(t, r)
        : v_flex().id("ss-list").flex_1().min_h(0).overflow_y_scrollbar().track_scroll(this.scroll).pb(8)
          .children(r.lines.map((l) => l.head
            ? div().px(14).pt(12).pb(4).flex_none().text_size(10.5).font_semibold().text_color(t.dim).child(l.head.toUpperCase())
            : this.row(l.item, l.index === this.at)));

    const spaceName = this.space?.name ?? "this space";
    const open = sel?.s.readonly ? "read-only" : sel?.terminal ? "go to it" : "resume in a new tab";

    return v_flex()
      .id("sessions")
      .track_focus(this.handle)
      .size_full().min_h(0)
      .bg(t.popover)
      .text_size(13)
      .on_key_down((e, cx) => {
        const n = r.items.length;
        // Ctrl+S, matched like the shipped picker matches Ctrl+D: by key and modifier.
        if (e.key === "s" && e.modifiers.control && !e.modifiers.platform && !e.modifiers.alt) {
          this.open(r.items[this.at], "split");
          cx.stop_propagation();
          return;
        }
        const move = (to) => {
          this.at = Math.max(0, Math.min(n - 1, to));
          const i = r.lines.findIndex((l) => l.index === this.at);
          // Reveal the group header too when the first row of a group is picked.
          this.scroll.scroll_to_item(i > 0 && r.lines[i - 1].head ? i - 1 : i);
        };
        switch (e.keystroke) {
          case "escape":
            if (this.filter) { this.input.set_value(""); this.filter = ""; break; }
            return this.close();
          case "down": case "ctrl-n": move(this.at + 1); break;
          case "up": case "ctrl-p": move(this.at - 1); break;
          case "pagedown": move(this.at + 8); break;
          case "pageup": move(this.at - 8); break;
          case "tab": case "shift-tab": this.toggle(cx); break;
          default: return;
        }
        cx.stop_propagation();
        cx.notify();
      })
      // Header: where we are, and which history we're looking at.
      .child(h_flex().px(18).pt(16).pb(12).gap(10).items_center()
        .child(div().text_size(15).font_semibold().text_color(t.foreground).child("Sessions"))
        .child(div().text_size(13).text_color(t.dim).child("·"))
        .child(div().flex_1().truncate().text_size(13).text_color(t.muted).child(this.all ? "every space" : spaceName))
        .child(h_flex().p(3).gap(2).rounded(8).bg(t.raised)
          .child(seg("This space", !this.all))
          .child(seg("All spaces", this.all)))
        .child(div().id("ss-esc").px(6).py(2).rounded(5).text_size(11).text_color(t.dim).cursor_pointer()
          .hover((s) => s.bg(t.hover).text_color(t.foreground)).on_click(() => this.close()).child("Esc")))
      .child(h_flex().mx(18).h(36).flex_none().px(10).gap(8).items_center().rounded(9).border_1().border_color(t.accent).bg(t.background)
        .child(svg("mods/workspace-chrome/search.svg").size(15).text_color(t.dim))
        .child(Input.new(this.input).flex_1().h_full().text_size(12.8).text_color(t.foreground)))
      // Body: the list, and the picked session beside it.
      // h_flex centers its children; the columns must fill the height instead.
      .child(h_flex().flex_1().min_h(0).mt(10).items_stretch().border_t(1).border_color(t.border)
        .child(v_flex().flex_1().min_w(0).min_h(0).pt(2).child(list))
        .child(v_flex().w(330).flex_none().min_h(0).p(18).border_l(1).border_color(t.border)
          .when(!r.loading && sel, (el) => el.child(this.detail(sel)))))
      // Footer: keys, and how far back history goes.
      .child(h_flex().px(18).py(10).gap(16).items_center().border_t(1).border_color(t.border)
        .child(key("↵", open))
        .when(!sel?.s.readonly, (el) => el.child(key("⌘↵", "beside this pane")))
        .child(key("⇥", this.all ? "this space" : "all spaces"))
        .child(div().flex_1())
        .child(div().text_size(11).text_color(t.dim).child(
          r.loading ? "" : `${r.items.length} session${r.items.length === 1 ? "" : "s"} · Claude keeps ${r.retention ?? 30} days`)));
  }
}
