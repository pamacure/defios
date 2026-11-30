// The Agents page. This Device: the Agent Profiles, a list and a form per
// profile with its grants and where it is included. Group: the
// edit-target Group's Providers. It renders the shell.AgentsView the Go
// side reports (main.UI.Agents) and redraws only on its own changes or a
// new edit-target Group, so a redraw of the app never drops what is
// being typed. UI text says "device" for a Node.
import { combo, setOptions } from "./combo.js";
import { call, grow, h, put } from "./dom.js";
import { avatar, forgetPicks, liveryPicker, randomFree } from "./livery.js";
import { callFailed, markInvalid, problemBox, showProblem } from "./notice.js";
import { secretField } from "./secretfield.js";

let av = null; // the AgentsView shown
let group = ""; // the Group it is for
let loading = "";
let open = ""; // the profile shown
let creating = false; // the new-profile form shows
let deleting = false; // Delete asks to confirm
let provOpen = ""; // the Provider whose form shows; NEW for a new one
let removing = ""; // the Provider whose Remove asks to confirm
let busy = false;
// What was typed in a form whose save was refused, to draw it again.
let profDraft = null;
let provDraft = null;
let profInputs = null; // the profile form's fields, while it shows
// The Livery the profile form has picked, until it is saved: { for: the
// Handle, or NEW, and livery }. A new profile starts with a random free one.
let picked = null;
// The field the last refusal named, outlined until edited: { where, field }.
let invalid = null;
// The Secrets chosen for an MCP Server not granted yet, by its ref.
const pendingEnv = new Map();
// The grant groups (Tools, Skills, MCP Servers) expanded, kept across
// redraws so a toggle does not fold its group shut.
const grantsOpen = new Set();
// The parts' bodies, made once: a view loaded while the page is not on
// screen draws into them, ready for when it is.
const deviceMount = h("div", { class: "agents" });
const groupMount = h("div", { class: "agents" });
let pending = null; // the load under way: its promise

const NEW = "\u0000new";

// The models each Provider lists, by the Provider as it is configured, so
// a form asks again only for one changed since. A list that failed is not
// kept: the next form asks again.
const modelLists = new Map(); // alias, URL and key Secret → Promise<ModelsView>
const MODEL_HINT = "The model its Provider runs, sent as the body's model.";

// agentsDevicePart is This Device's part: the Agent Profiles. The app
// shows it only once agentsReady.
export function agentsDevicePart() {
  return deviceMount;
}

// agentsGroupPart is the Group part: the edit-target Group's Providers.
export function agentsGroupPart() {
  return groupMount;
}

let epoch = 0; // bumped as the Node viewed changes, so a read from before lands nowhere

// agentsForget drops the view, as the Node viewed changes: the page loads
// anew for the one viewed now.
export function agentsForget() {
  epoch++;
  av = null;
  group = loading = "";
  pending = null;
  modelLists.clear();
}

// agentsReady: the view for s.EditGroup is loaded, so the page can show
// whole.
export const agentsReady = (s) => !!av && group === s.EditGroup;

// agentsLoad loads the view for s.EditGroup unless it is loaded or
// loading, and resolves once that load is done.
export function agentsLoad(s) {
  if (agentsReady(s)) return Promise.resolve();
  if (loading === s.EditGroup) return pending;
  pending = load(s.EditGroup);
  return pending;
}

// agentsRefresh reads the view again, as when the page is opened anew, and
// redraws only if it changed and no form is open: what is typed stays.
export async function agentsRefresh() {
  if (!av || loading || busy) return;
  const g = group;
  const at = epoch;
  const next = await call("Agents", open);
  if (at !== epoch || !next || next.Group !== g || g !== group || busy || creating || deleting || provOpen || removing) return;
  if (deviceMount.contains(document.activeElement) || groupMount.contains(document.activeElement)) return; // being typed in
  if (JSON.stringify({ ...next, Problem: null }) === JSON.stringify(av)) return;
  av = taken(next);
  if (!av.Open) open = "";
  draw();
}

// taken is a view read, its Problem (an open profile that could not be
// read) shown as a toast rather than kept.
function taken(next) {
  showProblem(next.Problem, { scope: "agents" });
  return { ...next, Problem: null };
}

// agentsOpen opens the profile handle, as from Talk's "Profile" link.
export function agentsOpen(handle) {
  if (av && !loading) openProfile(handle);
  else open = handle; // the load under way, or the next, opens it
}

async function load(g) {
  const at = epoch;
  loading = g;
  let next;
  try {
    next = await call("Agents", open);
  } finally {
    loading = "";
  }
  if (at !== epoch || !next || next.Group !== g) return;
  if (g !== group) {
    // A Group not shown before: nothing of the one before carries over.
    provOpen = removing = "";
    provDraft = null;
  }
  group = g;
  av = taken(next);
  if (!av.Open) open = "";
  draw();
}

// act calls method and shows the view it returns. Drafts typed are kept
// unless after, run on success, clears them.
async function act(method, args, after = () => {}) {
  if (busy) return;
  busy = true;
  invalid = null;
  draw();
  let next;
  try {
    next = await call(method, ...args);
  } catch (err) {
    showProblem(callFailed(err), { scope: "agents" });
  } finally {
    busy = false;
  }
  if (!next || next.Group !== group) {
    draw();
    return;
  }
  invalid = next.Problem && next.Field ? { where: next.Where, field: next.Field } : null;
  av = taken(next);
  if (!next.Problem) after(next);
  // A new profile added though its BRIEF.md was not written shows as made.
  if (next.Open && next.Where === "profile" && creating) { creating = false; open = next.Open.Handle; }
  if (!av.Open && !creating) open = "";
  draw();
  if (invalid) document.getElementById(fieldID(invalid.where, invalid.field))?.focus();
}

function draw() {
  if (!av) return;
  drawDevice();
  drawGroup();
}

const fieldID = (where, field) => `${where.startsWith("provider") || where === "new-provider" ? "pv" : "ag"}-${field}`;

// row is a labelled form row with its hint, outlined while it is the
// field the last refusal named (the refusal itself is a toast).
function row(where, field, label, input, hint) {
  if (invalid?.where === where && invalid.field === field) markInvalid(input, () => { invalid = null; });
  input.id = fieldID(where, field);
  return h("div", { class: "frow" },
    h("label", { for: input.id }, label),
    h("div", { class: "fcell" }, input, hint && h("p", { class: "hint" }, hint)));
}

// cell is row with its label above the field, for fields laid out side
// by side.
function cell(where, field, label, input, hint) {
  if (invalid?.where === where && invalid.field === field) markInvalid(input, () => { invalid = null; });
  input.id = fieldID(where, field);
  return h("div", { class: "ffield" },
    h("label", { for: input.id }, label),
    input, hint && h("p", { class: "hint" }, hint));
}

const text = (value, attrs = {}) => h("input", { class: "field left", autocomplete: "off", spellcheck: "false", value: value ?? "", ...attrs });
const area = (value, attrs = {}) => grow(h("textarea", { class: "field left area", spellcheck: "false", ...attrs }, value ?? ""));

// ---- This Device: Agent Profiles ----

function drawDevice() {
  const list = h("nav", { class: "plist", "aria-label": "Agent Profiles" },
    (av.Profiles ?? []).map((p) => h("button", {
      class: "pitem", "aria-current": !creating && p.Handle === open ? "true" : false, disabled: busy,
      // The open profile's own tab closes it, back to none open.
      onclick: () => openProfile(!creating && p.Handle === open ? "" : p.Handle),
    }, h("strong", {}, avatar(p.Livery), `@${p.Handle}`), h("span", {}, [p.Provider, p.Model, p.By && `written by @${p.By}`].filter(Boolean).join(" · ")))),
    h("button", { class: "pitem add", "aria-current": creating ? "true" : false, disabled: busy, onclick: () => {
      creating = true; deleting = false; profDraft = null; invalid = null; picked = null; forgetPicks(); draw();
    } }, "+ New agent"));
  let detail;
  if (creating) detail = profileForm(null);
  else if (av.Open) detail = h("div", {}, profileHead(av.Open), profileForm(av.Open), grants(av.Open));
  else detail = h("p", { class: "placeholder" }, av.Profiles?.length ? "Choose an agent to edit it." : "No agents on this device yet. Add one to include it in talk.");
  put(deviceMount,
    h("p", { class: "hint lead" }, "Agents are this device's own: each runs here, and answers in the Groups and conversations that include it."),
    problemBox(av.ProfilesProblem),
    av.Where === "delete" && av.Saved && h("p", { class: "saved", "aria-live": "polite" }, "Deleted."),
    h("div", { class: "pgrid" }, list, h("div", { class: "pdetail" }, detail)));
}

// openProfile opens the profile handle, or with "" closes the one open.
async function openProfile(handle) {
  creating = deleting = false;
  profDraft = null;
  picked = null;
  forgetPicks();
  invalid = null;
  pendingEnv.clear();
  open = handle;
  let next;
  try {
    next = await call("Agents", handle);
  } catch (err) {
    showProblem(callFailed(err), { scope: "agents" });
  }
  if (next?.Group === group) av = taken(next);
  draw();
}

function profileForm(o) {
  const where = o ? "profile" : "new-profile";
  const d = profDraft?.New === !o ? profDraft : o
    ? { Handle: o.Handle, Provider: o.Provider, Model: o.Model, MaxTurns: o.MaxTurns, Body: o.Body, Brief: o.Brief }
    : { Handle: "", Provider: "", Model: "", MaxTurns: "", Body: "", Brief: "" };
  const inputs = {
    Handle: text(d.Handle, { placeholder: "auditor" }),
    Provider: providerSelect(d.Provider, !o),
    Model: combo(text(d.Model, { placeholder: "claude-opus-5-5" })),
    MaxTurns: text(d.MaxTurns, { inputmode: "numeric", placeholder: "Default" }),
    Body: area(d.Body, { rows: 1, placeholder: '{"max_tokens": 4096}' }),
    Brief: area(d.Brief, { rows: 12, class: "field left area mono", placeholder: o ? "" : "A placeholder Agent Brief is written if this is left empty." }),
  };
  profInputs = o ? inputs : null;
  const modelHint = h("span", {}, MODEL_HINT);
  inputs.Provider.addEventListener("change", () => suggestModels(inputs.Provider.value, inputs.Model, modelHint));
  suggestModels(d.Provider, inputs.Model, modelHint);
  const saved = h("span", { class: "saved", "aria-live": "polite" }, av.Where === where && av.Saved ? "Saved." : "");
  for (const el of Object.values(inputs)) el.addEventListener("input", () => { saved.textContent = ""; });
  const key = o ? o.Handle : NEW;
  if (picked?.for !== key) picked = { for: key, livery: profDraft?.New === !o ? profDraft.Livery : o ? o.Livery : randomFree(av.FreeLiveries) };
  const swatch = h("span", { class: "livery-now" });
  const showPicked = () => put(swatch, avatar(picked.livery), picked.livery || "None");
  showPicked();
  const picker = liveryPicker({
    key: o ? `agent:${o.Handle}` : NEW, current: picked.livery, held: av.Liveries, disabled: busy,
    onPick: (l) => {
      picked.livery = l;
      saved.textContent = "";
      showPicked();
      picker.removeAttribute("aria-invalid");
      if (invalid?.field === "livery") invalid = null;
    },
  });
  const submit = h("button", { class: "btn primary", type: "submit", disabled: busy }, o ? "Save" : "Add agent");
  const providers = av.Providers ?? [];
  return h("form", {
    class: "gform",
    onsubmit: (e) => {
      e.preventDefault();
      const draft = { New: !o, Handle: o ? o.Handle : inputs.Handle.value.trim() };
      for (const k of ["Provider", "Model", "MaxTurns"]) draft[k] = inputs[k].value.trim();
      draft.Body = inputs.Body.value;
      draft.Brief = inputs.Brief.value;
      draft.Livery = picked.livery;
      profDraft = draft;
      act("SaveAgentProfile", [draft], () => { open = draft.Handle; creating = false; profDraft = null; picked = null; });
    },
  },
  !o && h("div", { class: "phead" }, h("div", { class: "ptitle" }, h("h3", {}, "New agent"))),
  o?.BriefProblem && problemBox({ ...o.BriefProblem, Message: `Its Agent Brief, BRIEF.md, could not be read, so it shows empty below. ${o.BriefProblem.Message}` }),
  h("div", { class: o ? "fgrid lv" : "fgrid four lv" },
    !o && cell(where, "handle", "Handle", inputs.Handle, "How talk mentions it, as @handle: lowercase letters and digits, joined by - or _."),
    cell(where, "provider", "Provider", inputs.Provider, providers.length
      ? `A Provider of ${group}, called by this name in each Group it answers in.`
      : `${group} has no Providers yet: add one under Group below.`),
    cell(where, "model", "Model ID", inputs.Model, modelHint),
    cell(where, "max_turns", "Max turns", inputs.MaxTurns, o?.MaxTurns
      ? "How many turns one run may take. Once set, it can be changed but not cleared."
      : "How many turns one run may take. Leave empty for the default."),
    liveryCell(where, swatch, picker)),
  cell(where, "brief", "Agent Brief", inputs.Brief, "Its Agent Brief, BRIEF.md: what this agent is and how it works. Each run reads it afresh, so a change applies to the next."),
  cell(where, "body", "Request body", inputs.Body, "Other request options, as a JSON object. Leave empty for none."),
  h("div", { class: "factions" }, saved,
    !o && h("button", { class: "btn", type: "button", onclick: () => { creating = false; profDraft = null; invalid = null; draw(); } }, "Cancel"),
    submit));
}

// liveryCell is the profile's Livery: what Talk marks it with, on this
// device only. The picker applies on Save, as the form's other fields do.
function liveryCell(where, now, picker) {
  // A refusal outlines it until the next pick.
  if (invalid?.where === where && invalid.field === "livery") picker.setAttribute("aria-invalid", "true");
  picker.id = fieldID(where, "livery");
  picker.tabIndex = -1;
  return h("div", { class: "ffield livery" },
    h("span", { class: "label" }, "Livery ", now),
    picker,
    h("p", { class: "hint" }, "The colour and brick Talk marks it with, wherever it writes or is mentioned. Only this device sees it."));
}

// suggestModels has the Model ID field suggest what Provider alias lists,
// saying in hint how that went; the field takes any Model ID whatever it
// lists.
async function suggestModels(alias, input, hint) {
  input.dataset.provider = alias;
  setOptions(input, []);
  const got = providerModels(alias);
  if (!got) {
    hint.textContent = MODEL_HINT;
    return;
  }
  hint.textContent = `Asking ${alias} for its models…`;
  const m = await got;
  if (!input.isConnected || input.dataset.provider !== alias) return;
  if (m.Problem) {
    hint.textContent = `${m.Problem.Message} Type the Model ID instead.`;
    hint.title = m.Problem.Detail || "";
    return;
  }
  hint.title = "";
  setOptions(input, m.Models.map((x) => ({ value: x.ID, label: x.Name })));
  hint.textContent = m.Models.length
    ? `Pick one of the ${m.Models.length} models ${alias} lists, or type any Model ID.`
    : `${alias} lists no models: type the Model ID.`;
}

// providerModels is the list Provider alias gives, asked once per Provider
// as configured; null when the Group has no Provider by that name.
function providerModels(alias) {
  const p = alias && (av.Providers ?? []).find((x) => x.Alias === alias);
  if (!p) return null;
  const k = [alias, p.URL, p.APIKey].join("\u0000");
  let got = modelLists.get(k);
  if (!got) {
    const forget = () => { if (modelLists.get(k) === got) modelLists.delete(k); };
    got = call("ProviderModels", alias).then(
      (m) => { if (m.Problem) forget(); return m; },
      (err) => { forget(); return { Models: [], Problem: callFailed(err) }; });
    modelLists.set(k, got);
  }
  return got;
}

function providerSelect(value, isNew) {
  const aliases = (av.Providers ?? []).map((p) => p.Alias);
  return h("select", { class: "field left" },
    isNew && h("option", { value: "", selected: value === "" }, "Choose a Provider"),
    aliases.map((a) => h("option", { value: a, selected: a === value }, a)),
    value && !aliases.includes(value) && h("option", { value, selected: true }, `${value} (not in ${group})`));
}

// grant writes a grant or revoke at once, as the CLI's verbs do, keeping
// what is typed in the profile form above.
function grant(method, args) {
  if (profInputs) {
    const d = { New: false, Handle: open };
    for (const [k, el] of Object.entries(profInputs)) d[k] = k === "Body" || k === "Brief" ? el.value : el.value.trim();
    d.Livery = picked?.livery ?? "";
    profDraft = d;
  }
  act(method, args);
}

// grants are a profile's Tools, Skills and MCP Servers; toolPicker lays
// the Tools out by tier and family.
function grants(o) {
  const cat = av.Catalog ?? {};
  const union = (listed, granted) => [...new Set([...(listed ?? []), ...(granted ?? [])])].sort();
  const toggle = (ref, granted, label, desc) => h("div", { class: "grant" },
    h("label", { class: "check" },
      h("input", { type: "checkbox", checked: granted, disabled: busy,
        onchange: (e) => grant(e.target.checked ? "GrantAgent" : "RevokeAgent", e.target.checked ? [o.Handle, ref, []] : [o.Handle, ref]) }),
      h("span", {}, h("code", {}, label), desc && h("span", { class: "hint" }, desc))));

  const allTools = union(cat.Tools, o.Tools);
  const tools = toolPicker(o, allTools, (t) => toggle(t, o.Tools.includes(t), t));
  const skillDesc = Object.fromEntries((cat.Skills ?? []).map((s) => [s.Ref, s.Description]));
  const skills = union((cat.Skills ?? []).map((s) => s.Ref), o.Skills).map((ref) => toggle(ref, o.Skills.includes(ref), ref, skillDesc[ref] ?? "Its Plugin is not on this device."));
  const servers = new Map((cat.Servers ?? []).map((s) => [s.Ref, s]));
  for (const ref of Object.keys(o.MCP ?? {})) if (!servers.has(ref)) servers.set(ref, { Ref: ref, Env: o.MCP[ref], CommandLine: "" });
  const mcp = [...servers.values()].sort((a, b) => a.Ref.localeCompare(b.Ref)).map((s) => server(o, s));

  return h("section", { class: "gsec", "aria-label": "Grants" },
    h("h3", {}, "Grants"),
    h("p", { class: "hint" }, "What it may use. A change applies at once, from its next run."),
    av.CatalogProblem && problemBox({ ...av.CatalogProblem, Message: `This device's Plugins could not be read, so their Skills and MCP Servers may be missing below. ${av.CatalogProblem.Message}` }),
    fold("Tools", (o.Tools ?? []).length, allTools.length, tools),
    fold("Skills", (o.Skills ?? []).length, skills.length, skills.length ? h("div", { class: "grants cols wide" }, skills) : h("p", { class: "placeholder" }, "No Plugin on this device brings a Skill.")),
    fold("MCP Servers", Object.keys(o.MCP ?? {}).length, mcp.length, mcp.length ? h("div", { class: "grants cols servers" }, mcp) : h("p", { class: "placeholder" }, "No Plugin on this device brings an MCP Server.")));
}

// The tier the Tools picker shows, by profile Handle, while the profile
// grants no tiered Tool to fix it; and the family tab shown, by Handle
// and tier.
const toolTier = new Map();
const toolTab = new Map();

const TIERS = [["group", "Group", "Changes Triggers, Profiles and the like; included only in Group-level talk."],
  ["key", "Key", "Signs and fills for one Key; included only in a Key's Conversation."]];

// toolPicker is a profile's Tools by tier and family: a radio picks Group
// or Key, and tabs, one per family (a Tool's name up to its first _),
// show that tier's Tools with the untiered ones beside them. A profile
// grants Tools of one tier at most (ADR 0046), so once it grants one the
// other tier can't be picked. It redraws itself, keeping the form above.
function toolPicker(o, all, toggle) {
  const cat = av.Catalog ?? {};
  const keyTools = cat.KeyTools ?? [], groupTools = cat.GroupTools ?? [];
  const tierOf = (t) => keyTools.includes(t) ? "key" : groupTools.includes(t) ? "group" : "";
  const fixed = o.Tools.some((t) => tierOf(t) === "key") ? "key" : o.Tools.some((t) => tierOf(t) === "group") ? "group" : "";
  const family = (t) => t.split("_")[0];
  const el = h("div", { class: "toolpick" });

  const render = () => {
    const tier = fixed || toolTier.get(o.Handle) || "group";
    const shown = all.filter((t) => tierOf(t) === "" || tierOf(t) === tier);
    const families = [...new Set(shown.map(family))].sort();
    const tabKey = `${o.Handle}\u0000${tier}`;
    const tab = families.includes(toolTab.get(tabKey)) ? toolTab.get(tabKey) : families[0];
    const inTab = shown.filter((t) => family(t) === tab);
    const granted = (f) => shown.filter((t) => family(t) === f && o.Tools.includes(t)).length;

    el.replaceChildren(
      h("div", { class: "tiers", role: "radiogroup", "aria-label": "Tool tier" },
        TIERS.map(([v, label, note]) => {
          const locked = fixed && fixed !== v
            ? `It grants ${fixed === "key" ? "Key" : "Group"} Tools: revoke them to pick ${label} Tools.` : "";
          return h("label", { class: "check", title: locked || note },
            h("input", { type: "radio", name: `tier-${o.Handle}`, value: v, checked: tier === v, disabled: busy || !!locked,
              onchange: () => { toolTier.set(o.Handle, v); render(); } }),
            h("span", {}, h("strong", {}, `${label} tier`), h("span", { class: "hint" }, locked || note)));
        })),
      h("div", { class: "tabs tooltabs", role: "tablist", "aria-label": "Tool family" },
        families.map((f) => h("button", {
          type: "button", role: "tab", "aria-selected": f === tab ? "true" : "false",
          onclick: () => { if (f !== tab) { toolTab.set(tabKey, f); render(); } },
        }, f, h("span", { class: "count" }, `${granted(f)}/${shown.filter((t) => family(t) === f).length}`)))),
      h("div", { class: "tooltab", role: "tabpanel", "aria-label": `${tab} Tools` },
        inTab.length > 1 && allOf(tab, inTab),
        h("div", { class: "grants cols" }, inTab.map(toggle))));
  };
  // allOf grants or revokes every Tool of a tab at once: ticked when all
  // are granted, half-ticked when some are.
  const allOf = (f, tools) => {
    const on = tools.filter((t) => o.Tools.includes(t));
    const box = h("input", { type: "checkbox", checked: on.length === tools.length, disabled: busy,
      onchange: (e) => grant("SetAgentTools", e.target.checked
        ? [o.Handle, tools.filter((t) => !o.Tools.includes(t)), true]
        : [o.Handle, on, false]) });
    box.indeterminate = on.length > 0 && on.length < tools.length;
    return h("label", { class: "check allof" }, box, h("span", {}, `All ${f[0].toUpperCase()}${f.slice(1)} Tools`));
  };
  render();
  return el;
}

// fold is one grant group under a collapsing header that says how many of
// its grants are on, so a folded group still tells what the agent has.
function fold(label, on, of, body) {
  return h("details", {
    class: "gfold", open: grantsOpen.has(label),
    ontoggle: (e) => { if (e.target.open) grantsOpen.add(label); else grantsOpen.delete(label); },
  },
  h("summary", {}, h("h4", {}, label), h("span", { class: "hint" }, `${on} of ${of} granted`)),
  body);
}

// server is an MCP Server's grant: on or off, and which of the variables
// it asks for it is given, each the Secret of that name in this Group.
function server(o, s) {
  const granted = Object.hasOwn(o.MCP ?? {}, s.Ref);
  if (!granted && !pendingEnv.has(s.Ref)) pendingEnv.set(s.Ref, new Set(s.Env));
  const given = granted ? new Set(o.MCP[s.Ref]) : pendingEnv.get(s.Ref);
  const regrant = () => grant("GrantAgent", [o.Handle, s.Ref, s.Env.filter((n) => given.has(n))]);
  return h("div", { class: "grant server" },
    h("label", { class: "check" },
      h("input", { type: "checkbox", checked: granted, disabled: busy,
        onchange: (e) => {
          if (e.target.checked) { regrant(); return; }
          pendingEnv.set(s.Ref, new Set(o.MCP[s.Ref]));
          grant("RevokeAgent", [o.Handle, s.Ref]);
        } }),
      h("span", {}, h("code", {}, s.Ref), s.CommandLine && h("span", { class: "hint" }, `Runs ${s.CommandLine}`))),
    s.Env.length > 0 && h("div", { class: "envs" },
      h("p", { class: "hint" }, granted ? "Secrets it gets, from this Group:" : "Secrets it will get once granted, from this Group:"),
      s.Env.map((name) => h("div", { class: "env" },
        h("input", { type: "checkbox", checked: given.has(name), disabled: busy, "aria-label": `Give it $${name}`,
          onchange: (e) => {
            if (e.target.checked) given.add(name); else given.delete(name);
            if (granted) regrant();
          } }),
        secretField({ group, fixed: name }).el))));
}

// profileHead is an open profile's title: where it is included, and its
// Delete, which asks to confirm below it.
function profileHead(o) {
  const places = o.IncludedIn ?? [];
  return h("div", { class: "phead" },
    h("div", { class: "ptitle" },
      h("h3", {}, `@${o.Handle}`),
      o.By && h("span", { class: "chip warn", title: `An agent, @${o.By}, last wrote this profile. Read it before you include it anywhere.` }, `written by @${o.By}`),
      h("div", { class: "places", "aria-label": "Included in" },
        places.length
          ? [h("span", { class: "hint" }, "Included in"), places.map((p) => h("span", { class: "chip ok" }, `${p.Group} · ${p.Where}`))]
          : h("span", { class: "hint" }, "Included nowhere yet. Include it in a conversation from Talk."))),
    !deleting && h("button", { class: "btn", type: "button", disabled: busy, onclick: () => { deleting = true; draw(); } }, "Delete…"),
    deleting && h("div", { class: "warning", role: "alert" },
      places.length
        ? h("p", {}, `@${o.Handle} is included in ${places.map((p) => `${p.Group} — ${p.Where}`).join(", ")}. Exclude it there first, on Talk. Then it can be deleted.`)
        : h("p", {}, `Delete @${o.Handle}? Its config and BRIEF.md are removed from this device.`),
      h("div", { class: "row" },
        h("button", { class: "btn danger", type: "button", disabled: busy || places.length > 0,
          onclick: () => act("DeleteAgentProfile", [o.Handle], () => { open = ""; deleting = false; profDraft = null; }) }, "Delete"),
        h("button", { class: "btn", type: "button", onclick: () => { deleting = false; draw(); } }, "Cancel"))));
}

// ---- Group: Providers ----

function drawGroup() {
  const list = av.Providers ?? [];
  put(groupMount,
    h("h3", {}, "Providers"),
    h("p", { class: "hint lead" }, `The LLM APIs agents call in ${group}. They are this device's own config, never shared with the Group.`),
    problemBox(av.ProvidersProblem),
    av.Where === "provider:" + removing && av.Saved && h("p", { class: "saved", "aria-live": "polite" }, "Removed."),
    h("div", { class: "providers" },
      list.length === 0 && provOpen !== NEW && h("p", { class: "placeholder" }, `${group} has no Providers yet.`),
      list.map((p) => providerRow(p)),
      provOpen === NEW
        ? providerForm(null)
        : h("button", { class: "btn", disabled: busy, onclick: () => { provOpen = NEW; provDraft = null; invalid = null; draw(); } }, "+ Add Provider")));
}

function providerRow(p) {
  const head = h("div", { class: "prow" },
    h("div", { class: "who" }, h("strong", {}, p.Alias), h("code", { title: p.URL }, p.URL)),
    h("span", { class: "chip" }, p.Shape),
    h("span", { class: `chip ${p.APIKey ? "ok" : ""}` }, p.APIKey ? `Key: ${p.APIKey}` : "No API key"),
    provOpen !== p.Alias && h("button", { class: "link", disabled: busy, onclick: () => { provOpen = p.Alias; provDraft = null; removing = ""; invalid = null; draw(); } }, "Edit"));
  return h("div", { class: "provider" }, head, provOpen === p.Alias && providerForm(p));
}

function providerForm(p) {
  const where = p ? `provider:${p.Alias}` : "new-provider";
  const d = provDraft?.New === !p ? provDraft : p
    ? { Alias: p.Alias, Preset: "", BaseURL: p.BaseURL, APIPath: p.APIPath, APIKey: p.APIKey, Body: p.Body }
    : { Alias: "", Preset: "", BaseURL: "", APIPath: "", APIKey: "", Body: "" };
  const alias = text(d.Alias, { placeholder: "claude" });
  const preset = h("select", { class: "field left" },
    h("option", { value: "", selected: !d.Preset }, "Blank: give its URL and API path"),
    (av.Presets ?? []).map((n) => h("option", { value: n, selected: n === d.Preset }, n)));
  const baseURL = text(d.BaseURL, { type: "url", placeholder: "https://api.example.com" });
  const apiPath = text(d.APIPath, { placeholder: "/v1/messages" });
  const fromPreset = () => {
    const on = !!preset.value;
    baseURL.placeholder = on ? "From the preset" : "https://api.example.com";
    apiPath.placeholder = on ? "From the preset" : "/v1/messages";
    if (on && !alias.value) alias.value = preset.value;
  };
  preset.addEventListener("change", fromPreset);
  if (d.Preset) fromPreset();
  const key = secretField({ group, id: `pv-api_key`, value: d.APIKey, noneLabel: "No API key" });
  const body = area(d.Body, { rows: 1, placeholder: '{"max_tokens": 4096}' });
  const keyRow = row(where, "api_key", "API key", h("div", {}), "A Secret of this Group, sent only to this Provider's base URL.");
  keyRow.querySelector(".fcell").firstChild.replaceWith(key.el);
  const saved = h("span", { class: "saved", "aria-live": "polite" }, av.Where === where && av.Saved ? "Saved." : "");
  return h("form", {
    class: p ? "gform pform" : "gform pform new",
    onsubmit: (e) => {
      e.preventDefault();
      const draft = { New: !p, Alias: p ? p.Alias : alias.value.trim(), Preset: p ? "" : preset.value,
        BaseURL: baseURL.value.trim(), APIPath: apiPath.value.trim(), APIKey: key.value, Body: body.value };
      provDraft = draft;
      act("SaveProvider", [draft], () => { provOpen = ""; provDraft = null; });
    },
  },
  !p && h("h3", {}, "New Provider"),
  !p && row(where, "alias", "Name", alias, "What agents name it by: lowercase letters, digits, - and _."),
  !p && row(where, "preset", "Start from", preset, "A preset fills the URL and API path; anything typed below overrides it."),
  row(where, "base_url", "Base URL", baseURL),
  row(where, "api_path", "API path", apiPath, "Its suffix picks the API: /messages, /chat/completions or /responses."),
  keyRow,
  row(where, "body", "Request body", body, "Options every agent on it sends, as a JSON object. Leave empty for none."),
  h("div", { class: "factions" }, saved,
    p && (removing === p.Alias
      ? h("span", { class: "confirm" }, `Remove ${p.Alias}? Agents on it stop working in ${group}.`,
        h("button", { class: "btn danger", type: "button", disabled: busy, onclick: () => act("RemoveProvider", [p.Alias], () => { provOpen = ""; provDraft = null; }) }, "Remove"),
        h("button", { class: "btn", type: "button", onclick: () => { removing = ""; draw(); } }, "Keep"))
      : h("button", { class: "btn", type: "button", disabled: busy, onclick: () => { removing = p.Alias; draw(); } }, "Remove…")),
    h("button", { class: "btn", type: "button", onclick: () => { provOpen = removing = ""; provDraft = null; invalid = null; draw(); } }, "Cancel"),
    h("button", { class: "btn primary", type: "submit", disabled: busy }, p ? "Save" : "Add Provider")));
}
