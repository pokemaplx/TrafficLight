// @ts-check
import { copy } from "./clipboard.js";
import { JSON_SYNTAX } from "./constants.js";
import { highlightCode } from "./highlight.js";
import { makeSection, setSectionOpen } from "./inspector.js";
import { prefs, savePrefs } from "./prefs.js";
import { setNodeOpen, setNodeOpenDeep } from "./tree.js";
import { toast, ui } from "./ui.js";

const STORAGE_KEY = "trafficlight_sender";

/** @typedef {{ id: number, name: string, request_message?: string, response_message?: string }} MethodItem */

/** @type {MethodItem[]} */
let allMethods = [];
/** @type {Map<number, MethodItem>} */
let methodsById = new Map();
let methodsLoaded = false;
let currentTarget = "mitm";
let currentFormat = "json";
let currentRespTab = "tree";
let sending = false;
/** @type {Array<{ id: string, remote_addr?: string, connected_at?: number }>} */
let connectedAgents = [];
/** @type {(() => void) | null} */
let renderAgentsHook = null;
/** @type {any} */
let lastResult = null;
/** @type {Array<{ req: any, res: any, time: string }>} */
let historyItems = [];

const $ = (id) => /** @type {HTMLElement} */ (document.getElementById(id));
const $input = (id) => /** @type {HTMLInputElement} */ (document.getElementById(id));
const $textarea = (id) => /** @type {HTMLTextAreaElement} */ (document.getElementById(id));
const $btn = (id) => /** @type {HTMLButtonElement} */ (document.getElementById(id));

export function updateSenderAgents(agents) {
  connectedAgents = Array.isArray(agents) ? agents : [];
  if (renderAgentsHook) renderAgentsHook();
}

function loadSavedConfig() {
  try {
    return JSON.parse(localStorage.getItem(STORAGE_KEY) || "{}");
  } catch {
    return {};
  }
}

function saveConfig(cfg) {
  try {
    localStorage.setItem(STORAGE_KEY, JSON.stringify(cfg));
  } catch {
    // ignore storage errors
  }
}

function latLngE6(latInput, lngInput) {
  const lat = parseFloat(latInput.value) || 41.651905;
  const lng = parseFloat(lngInput.value) || -0.862491;
  return {
    latE6: Math.round(lat * 1e6),
    lngE6: Math.round(lng * 1e6),
  };
}

function buildPreset(key, latInput, lngInput) {
  const { latE6, lngE6 } = latLngE6(latInput, lngInput);
  switch (key) {
    case "wayfarer_pois":
      return {
        method: 620601,
        format: "json",
        useTemplateIfAvailable: true,
        payload: JSON.stringify({ location: { latitudeE6: latE6, longitudeE6: lngE6 } }, null, 2),
      };
    case "wayfarer_images":
      return {
        method: 620500,
        format: "json",
        useTemplateIfAvailable: true,
        payload: JSON.stringify({ poiId: "" }, null, 2),
      };
    case "wayfarer_vote":
      return {
        method: 620501,
        format: "json",
        useTemplateIfAvailable: true,
        payload: JSON.stringify({ imageId: "", poiId: "", vote: true }, null, 2),
      };
    case "wayfarer_add_photo":
      return {
        method: 620100,
        format: "json",
        useTemplateIfAvailable: true,
        payload: JSON.stringify({ poiId: "", asyncFileUpload: true }, null, 2),
      };
    case "wayfarer_edit_text":
      return {
        method: 620101,
        format: "json",
        useTemplateIfAvailable: true,
        payload: JSON.stringify({ poiId: "", title: "", description: "" }, null, 2),
      };
    case "wayfarer_edit_loc":
      return {
        method: 620102,
        format: "json",
        useTemplateIfAvailable: true,
        payload: JSON.stringify({ poiId: "", latE6, lngE6 }, null, 2),
      };
    case "wayfarer_takedown":
      return {
        method: 620103,
        format: "json",
        useTemplateIfAvailable: true,
        payload: JSON.stringify({ poiId: "", reason: 5 }, null, 2),
      };
    case "wayfarer_subs":
      return { method: 620001, format: "json", payload: "{}" };
    case "get_player":
      return { method: 2, format: "json", payload: "{}" };
    case "get_inventory":
      return { method: 4, format: "json", payload: "{}" };
    case "get_map_objects":
      return { method: 106, format: "json", loadTemplate: true, payload: "{}" };
    default:
      return null;
  }
}

export function initSender() {
  const viewTabs = $("view-tabs");
  const senderView = $("sender-view");
  const targetTabsEl = $("sender-target-tabs");
  const agentDotEl = $("sender-agent-dot");
  const agentDropdownEl = $("sender-agent-dropdown");
  const agentTriggerEl = $btn("sender-agent-trigger");
  const agentTriggerDotEl = $("sender-agent-trigger-dot");
  const agentLabelEl = $("sender-agent-label");
  const agentMenuEl = $("sender-agent-menu");
  const zygardeUrlEl = $input("sender-zygarde-url");
  const moveEl = $input("sender-move");
  const endpointEl = $input("sender-endpoint");
  const secretEl = $input("sender-secret");
  const workerEl = $input("sender-worker");
  const deviceEl = $input("sender-device");
  const latEl = $input("sender-lat");
  const lngEl = $input("sender-lng");
  const timeoutEl = $input("sender-timeout");
  const methodDropdownEl = $("sender-method-dropdown");
  const methodSearchEl = $input("sender-method-search");
  const methodMenuEl = $("sender-method-menu");
  const methodIdEl = $input("sender-method-id");
  const templateBtn = $btn("sender-template-btn");
  const methodMetaEl = $("sender-method-meta");
  const payloadEl = $textarea("sender-payload");
  const fieldsBoxEl = /** @type {HTMLDetailsElement} */ ($("sender-fields-box"));
  const fieldsCountEl = $("sender-fields-count");
  const fieldsListEl = $("sender-fields-list");
  const injectEl = $input("sender-inject");
  const sendBtn = $btn("sender-send-btn");
  const sendLabelEl = $("sender-send-label");
  const formatTabsEl = $("sender-format-tabs");
  const respTabsEl = $("sender-resp-tabs");
  const respToolsEl = $("sender-resp-tools");
  const expandBtn = $btn("sender-expand-btn");
  const collapseBtn = $btn("sender-collapse-btn");
  const typesToggleEl = $input("sender-types-toggle");
  const copyBtn = $btn("sender-copy-btn");
  const statusBadgeEl = $("sender-status-badge");
  const respStatsEl = $("sender-resp-stats");
  const respErrorEl = $("sender-resp-error");
  const respEmptyEl = $("sender-resp-empty");
  const richOutputEl = $("sender-rich-output");
  const outputEl = $("sender-output");
  const historyWrapEl = $("sender-history");
  const historyListEl = $("sender-history-list");
  const presetsEl = $("sender-presets");
  const senderSectionState = new Map();

  typesToggleEl.checked = Boolean(prefs.types);
  typesToggleEl.addEventListener("change", () => {
    prefs.types = typesToggleEl.checked;
    savePrefs();
    ui.typesToggle.checked = prefs.types;
    richOutputEl.classList.toggle("no-types", !prefs.types);
    for (const body of ui.panes.querySelectorAll(".pane-body")) body.classList.toggle("no-types", !prefs.types);
  });

  expandBtn.addEventListener("click", () => {
    for (const section of richOutputEl.querySelectorAll(".section")) {
      setSectionOpen(section, true);
      for (const node of section.querySelectorAll(".tree > .tn")) setNodeOpenDeep(node, true);
    }
  });

  collapseBtn.addEventListener("click", () => {
    for (const section of richOutputEl.querySelectorAll(".section")) {
      for (const node of section.querySelectorAll(".tree > .tn")) setNodeOpenDeep(node, false);
    }
  });

  richOutputEl.addEventListener("click", (event) => {
    const target = /** @type {HTMLElement | null} */ (event.target);
    if (!target) return;

    const copyButton = target.closest("[data-copy]");
    if (copyButton) {
      const section = /** @type {any} */ (copyButton.closest(".section"));
      const message = section?._message;
      if (!message) return;
      const format = copyButton.getAttribute("data-copy");
      const text =
        format === "json"
          ? JSON.stringify(message.json ?? null, null, 2)
          : format === "text"
            ? message.text
            : message.base64;
      copy(text, `${message.name || "message"} as ${format === "json" ? "JSON" : format}`);
      return;
    }

    const head = target.closest(".section-head");
    if (head && head.parentElement) {
      setSectionOpen(head.parentElement, !head.parentElement.classList.contains("open"));
      return;
    }

    const line = target.closest(".tl.x");
    if (line && line.parentElement && !window.getSelection()?.toString()) {
      const node = line.parentElement;
      const open = !node.classList.contains("open");
      if (event.altKey) setNodeOpenDeep(node, open);
      else setNodeOpen(node, open);
    }
  });

  // Restore saved connection config
  const saved = loadSavedConfig();
  currentTarget = saved.target === "rotom" || saved.target === "zygarde" ? saved.target : "mitm";
  let selectedAgentId = typeof saved.agentId === "string" ? saved.agentId : "";
  moveEl.checked = Boolean(saved.move);
  zygardeUrlEl.value = saved.zygardeUrl ?? "http://127.0.0.1:8080";
  endpointEl.value = saved.endpoint ?? "ws://127.0.0.1:7071/control";
  secretEl.value = saved.secret ?? "";
  workerEl.value = saved.workerId ?? "trafficlight-sender";
  deviceEl.value = saved.deviceId ?? "";
  latEl.value = saved.lat ?? "41.651905";
  lngEl.value = saved.lng ?? "-0.862491";
  timeoutEl.value = saved.timeout ?? "20";
  injectEl.checked = saved.inject !== false;
  if (saved.method) methodIdEl.value = String(saved.method);
  if (typeof saved.payload === "string") payloadEl.value = saved.payload;

  const persist = () => {
    saveConfig({
      target: currentTarget,
      agentId: selectedAgentId,
      move: moveEl.checked,
      zygardeUrl: zygardeUrlEl.value.trim(),
      endpoint: endpointEl.value.trim(),
      secret: secretEl.value,
      workerId: workerEl.value.trim(),
      deviceId: deviceEl.value.trim(),
      lat: latEl.value,
      lng: lngEl.value,
      timeout: timeoutEl.value,
      inject: injectEl.checked,
      method: Number(methodIdEl.value) || undefined,
      payload: payloadEl.value,
    });
  };

  function setTarget(target) {
    currentTarget = target === "rotom" || target === "zygarde" ? target : "mitm";
    for (const btn of targetTabsEl.querySelectorAll("[data-target]")) {
      btn.setAttribute("aria-selected", String(btn.getAttribute("data-target") === currentTarget));
    }
    for (const el of senderView.querySelectorAll(".target-mitm-only")) {
      /** @type {HTMLElement} */ (el).hidden = currentTarget !== "mitm";
    }
    for (const el of senderView.querySelectorAll(".target-zygarde-only")) {
      /** @type {HTMLElement} */ (el).hidden = currentTarget !== "zygarde";
    }
    for (const el of senderView.querySelectorAll(".target-rotom-only")) {
      /** @type {HTMLElement} */ (el).hidden = currentTarget !== "rotom";
    }
    for (const el of senderView.querySelectorAll(".target-move-only")) {
      /** @type {HTMLElement} */ (el).hidden = currentTarget === "rotom";
    }
    persist();
  }

  targetTabsEl.addEventListener("click", (event) => {
    const btn = /** @type {HTMLElement | null} */ (event.target)?.closest("[data-target]");
    if (btn) setTarget(btn.getAttribute("data-target") || "mitm");
  });

  function closeAgentMenu() {
    agentMenuEl.hidden = true;
    agentTriggerEl.setAttribute("aria-expanded", "false");
  }

  agentTriggerEl.addEventListener("click", (event) => {
    event.stopPropagation();
    const nextOpen = agentMenuEl.hidden;
    agentMenuEl.hidden = !nextOpen;
    agentTriggerEl.setAttribute("aria-expanded", String(nextOpen));
  });

  document.addEventListener("pointerdown", (event) => {
    const target = /** @type {Node} */ (event.target);
    if (!agentMenuEl.hidden && !agentDropdownEl.contains(target)) {
      closeAgentMenu();
    }
    if (!methodMenuEl.hidden && !methodDropdownEl.contains(target)) {
      methodMenuEl.hidden = true;
    }
  });

  function renderAgents() {
    const hasAgents = connectedAgents.length > 0;
    agentDotEl.classList.toggle("online", hasAgents);
    agentTriggerDotEl.classList.toggle("online", hasAgents);

    if (!hasAgents) {
      selectedAgentId = "";
      agentLabelEl.textContent = "No MITM device connected";
      const empty = document.createElement("div");
      empty.className = "sender-dropdown-empty";
      empty.textContent = "No MITM device connected";
      agentMenuEl.replaceChildren(empty);
      return;
    }

    if (!selectedAgentId || !connectedAgents.some((a) => a.id === selectedAgentId)) {
      selectedAgentId = connectedAgents[0].id;
    }
    agentLabelEl.textContent = selectedAgentId;

    agentMenuEl.replaceChildren(
      ...connectedAgents.map((a) => {
        const item = document.createElement("button");
        item.type = "button";
        item.role = "option";
        const isSel = a.id === selectedAgentId;
        item.className = "sender-dropdown-item" + (isSel ? " selected" : "");
        item.setAttribute("aria-selected", String(isSel));

        const dot = document.createElement("span");
        dot.className = "agent-dot online";
        const name = document.createElement("span");
        name.className = "sender-dropdown-item-name";
        name.textContent = a.id;
        item.append(dot, name);

        if (isSel) {
          const check = document.createElement("span");
          check.className = "sender-dropdown-check";
          check.textContent = "✓";
          item.append(check);
        }

        item.addEventListener("click", () => {
          selectedAgentId = a.id;
          persist();
          renderAgents();
          closeAgentMenu();
        });
        return item;
      }),
    );
  }
  renderAgentsHook = renderAgents;
  renderAgents();
  setTarget(currentTarget);

  async function refreshAgents() {
    try {
      const res = await fetch("api/sender/agents");
      if (!res.ok) return;
      const data = await res.json();
      updateSenderAgents(data.agents);
    } catch {
      // ignore
    }
  }

  for (const el of [zygardeUrlEl, moveEl, endpointEl, secretEl, workerEl, deviceEl, latEl, lngEl, timeoutEl, methodIdEl, payloadEl]) {
    el.addEventListener("change", persist);
  }
  injectEl.addEventListener("change", persist);

  function setView(view) {
    const isSender = view === "sender";
    document.body.classList.toggle("view-sender", isSender);
    ui.main.hidden = isSender;
    senderView.hidden = !isSender;
    for (const btn of viewTabs.querySelectorAll("[data-view]")) {
      btn.setAttribute("aria-selected", String(btn.getAttribute("data-view") === view));
    }
    if (isSender) {
      void refreshAgents();
      if (!methodsLoaded) void loadMethods();
    }
  }

  viewTabs.addEventListener("click", (event) => {
    const btn = /** @type {HTMLElement | null} */ (event.target)?.closest("[data-view]");
    if (!btn) return;
    setView(btn.getAttribute("data-view") || "traffic");
  });

  function setFormat(format) {
    currentFormat = format;
    for (const btn of formatTabsEl.querySelectorAll("[data-format]")) {
      btn.setAttribute("aria-selected", String(btn.getAttribute("data-format") === format));
    }
    if (format === "json") {
      payloadEl.placeholder = '{"location": {"latitudeE6": 41651905, "longitudeE6": -862491}}';
    } else if (format === "base64") {
      payloadEl.placeholder = "Base64-encoded protobuf wire bytes (leave empty for empty message)";
    } else {
      payloadEl.placeholder = "Hex-encoded protobuf wire bytes, e.g. 0a 0b 08 ... (leave empty for empty message)";
    }
  }

  formatTabsEl.addEventListener("click", (event) => {
    const btn = /** @type {HTMLElement | null} */ (event.target)?.closest("[data-format]");
    if (btn) setFormat(btn.getAttribute("data-format") || "json");
  });

  function setRespTab(tab) {
    currentRespTab = tab;
    for (const btn of respTabsEl.querySelectorAll("[data-resp-tab]")) {
      btn.setAttribute("aria-selected", String(btn.getAttribute("data-resp-tab") === tab));
    }
    renderResponseOutput();
  }

  respTabsEl.addEventListener("click", (event) => {
    const btn = /** @type {HTMLElement | null} */ (event.target)?.closest("[data-resp-tab]");
    if (btn) setRespTab(btn.getAttribute("data-resp-tab") || "json");
  });

  let methodHighlightIdx = -1;
  /** @type {MethodItem[]} */
  let filteredMethodItems = [];

  function renderMethodMenu(query) {
    const q = (query || "").trim().toLowerCase();
    if (!allMethods.length) {
      methodMenuEl.hidden = true;
      return;
    }
    const matches = [];
    for (const m of allMethods) {
      if (
        !q ||
        String(m.id).includes(q) ||
        (m.name && m.name.toLowerCase().includes(q)) ||
        (m.request_message && m.request_message.toLowerCase().includes(q))
      ) {
        matches.push(m);
        if (matches.length >= 60) break;
      }
    }
    filteredMethodItems = matches;
    methodHighlightIdx = matches.length ? 0 : -1;

    if (!matches.length) {
      const empty = document.createElement("div");
      empty.className = "sender-dropdown-empty";
      empty.textContent = "No matching RPC methods";
      methodMenuEl.replaceChildren(empty);
      methodMenuEl.hidden = false;
      return;
    }

    const curId = Number(methodIdEl.value);
    methodMenuEl.replaceChildren(
      ...matches.map((m, idx) => {
        const btn = document.createElement("button");
        btn.type = "button";
        btn.role = "option";
        const isSel = m.id === curId;
        btn.className =
          "sender-dropdown-item" +
          (isSel ? " selected" : "") +
          (idx === methodHighlightIdx ? " active" : "");
        btn.dataset.idx = String(idx);

        const idSpan = document.createElement("span");
        idSpan.className = "sender-method-opt-id";
        idSpan.textContent = String(m.id);

        const nameSpan = document.createElement("span");
        nameSpan.className = "sender-dropdown-item-name";
        nameSpan.textContent = m.name || "(unnamed)";

        btn.append(idSpan, nameSpan);
        if (isSel) {
          const check = document.createElement("span");
          check.className = "sender-dropdown-check";
          check.textContent = "✓";
          btn.append(check);
        }
        btn.addEventListener("mousedown", (e) => {
          e.preventDefault();
          selectMethodItem(m);
        });
        return btn;
      }),
    );
    methodMenuEl.hidden = false;
  }

  function selectMethodItem(m) {
    methodIdEl.value = String(m.id);
    methodSearchEl.value = m.name ? `${m.id} — ${m.name}` : String(m.id);
    methodMenuEl.hidden = true;
    persist();
    void loadTemplate(m.id, false);
  }

  function updateMethodHighlight(delta) {
    if (!filteredMethodItems.length) return;
    methodHighlightIdx = (methodHighlightIdx + delta + filteredMethodItems.length) % filteredMethodItems.length;
    const children = methodMenuEl.querySelectorAll(".sender-dropdown-item");
    children.forEach((el, i) => {
      el.classList.toggle("active", i === methodHighlightIdx);
      if (i === methodHighlightIdx) el.scrollIntoView({ block: "nearest" });
    });
  }

  async function loadMethods() {
    methodsLoaded = true;
    try {
      const response = await fetch("api/sender/methods");
      if (response.status === 401) {
        location.assign("login");
        return;
      }
      if (!response.ok) throw new Error(`HTTP ${response.status}`);
      const data = await response.json();
      allMethods = Array.isArray(data.methods) ? data.methods : [];
      methodsById = new Map(allMethods.map((m) => [m.id, m]));

      const curId = Number(methodIdEl.value);
      if (curId > 0) {
        syncMethodSearchFromId(curId);
        void loadTemplate(curId, false);
      }
    } catch (err) {
      methodsLoaded = false;
      methodMetaEl.textContent = "Couldn't load method registry";
    }
  }

  function syncMethodSearchFromId(id) {
    const m = methodsById.get(id);
    if (m) {
      methodSearchEl.value = m.name ? `${m.id} — ${m.name}` : String(m.id);
    }
  }

  methodSearchEl.addEventListener("focus", () => {
    if (!methodsLoaded) void loadMethods();
    renderMethodMenu(methodSearchEl.value.includes(" — ") ? "" : methodSearchEl.value);
  });

  methodSearchEl.addEventListener("input", () => {
    renderMethodMenu(methodSearchEl.value);
  });

  methodSearchEl.addEventListener("keydown", (event) => {
    if (methodMenuEl.hidden) {
      if (event.key === "ArrowDown") {
        event.preventDefault();
        renderMethodMenu(methodSearchEl.value.includes(" — ") ? "" : methodSearchEl.value);
      }
      return;
    }
    if (event.key === "ArrowDown") {
      event.preventDefault();
      updateMethodHighlight(1);
    } else if (event.key === "ArrowUp") {
      event.preventDefault();
      updateMethodHighlight(-1);
    } else if (event.key === "Enter") {
      if (methodHighlightIdx >= 0 && filteredMethodItems[methodHighlightIdx]) {
        event.preventDefault();
        selectMethodItem(filteredMethodItems[methodHighlightIdx]);
      }
    } else if (event.key === "Escape") {
      event.preventDefault();
      methodMenuEl.hidden = true;
    }
  });

  methodSearchEl.addEventListener("change", () => {
    const raw = methodSearchEl.value.trim();
    if (!raw) return;
    const idMatch = /^(\d+)/.exec(raw);
    let foundId = idMatch ? Number(idMatch[1]) : 0;
    if (!foundId) {
      const upper = raw.toUpperCase();
      const hit = allMethods.find((m) => m.name && m.name.toUpperCase() === upper);
      if (hit) foundId = hit.id;
    }
    if (foundId > 0) {
      methodIdEl.value = String(foundId);
      persist();
      void loadTemplate(foundId, false);
    }
  });

  methodIdEl.addEventListener("change", () => {
    const id = Number(methodIdEl.value);
    if (id > 0) {
      syncMethodSearchFromId(id);
      void loadTemplate(id, false);
    }
  });

  async function loadTemplate(methodId, overwritePayload) {
    if (!methodId || methodId <= 0) return null;
    try {
      const response = await fetch(`api/sender/template/${methodId}`);
      if (response.status === 401) {
        location.assign("login");
        return null;
      }
      if (!response.ok) return null;
      const data = await response.json();

      const parts = [];
      if (data.name) parts.push(data.name);
      else parts.push(`Method #${methodId}`);
      if (data.request_message) parts.push(`Req: ${data.request_message}`);
      if (data.response_message) parts.push(`Resp: ${data.response_message}`);
      if (!data.has_descriptor) parts.push("No request descriptor (use Base64/Hex for non-empty payload)");
      methodMetaEl.textContent = parts.join(" · ");

      const fields = Array.isArray(data.fields) ? data.fields : [];
      if (fields.length > 0) {
        fieldsBoxEl.hidden = false;
        fieldsCountEl.textContent = `(${fields.length})`;
        fieldsListEl.replaceChildren(
          ...fields.map((f) => {
            const row = document.createElement("div");
            row.className = "sender-field-item";
            const nameSpan = document.createElement("code");
            nameSpan.className = "sender-field-name";
            nameSpan.textContent = f.json_name || f.name;
            const typeSpan = document.createElement("span");
            typeSpan.className = "sender-field-type";
            typeSpan.textContent = (f.repeated ? "repeated " : "") + f.type;
            const numSpan = document.createElement("span");
            numSpan.className = "sender-field-num";
            numSpan.textContent = `#${f.number}`;
            row.append(numSpan, nameSpan, typeSpan);
            if (Array.isArray(f.enum_values) && f.enum_values.length) {
              const enumSpan = document.createElement("span");
              enumSpan.className = "sender-field-enum";
              enumSpan.textContent = f.enum_values.join(" | ");
              row.append(enumSpan);
            }
            return row;
          }),
        );
      } else {
        fieldsBoxEl.hidden = true;
        fieldsListEl.replaceChildren();
      }

      if (overwritePayload && data.has_descriptor) {
        setFormat("json");
        payloadEl.value = JSON.stringify(data.template ?? {}, null, 2);
        persist();
      }
      return data;
    } catch {
      return null;
    }
  }

  templateBtn.addEventListener("click", async () => {
    const id = Number(methodIdEl.value);
    if (!id || id <= 0) {
      toast("Enter a method ID first");
      return;
    }
    const data = await loadTemplate(id, true);
    if (data && !data.has_descriptor) {
      toast("No request proto descriptor for this method");
    } else if (data) {
      toast("Template loaded");
    }
  });

  presetsEl.addEventListener("click", async (event) => {
    const btn = /** @type {HTMLElement | null} */ (event.target)?.closest("[data-preset]");
    if (!btn) return;
    const key = btn.getAttribute("data-preset") || "";
    const preset = buildPreset(key, latEl, lngEl);
    if (!preset) return;

    methodIdEl.value = String(preset.method);
    syncMethodSearchFromId(preset.method);
    setFormat(preset.format || "json");
    payloadEl.value = preset.payload;
    persist();

    const tpl = await loadTemplate(preset.method, Boolean(preset.loadTemplate));
    if (tpl && tpl.has_descriptor && preset.useTemplateIfAvailable && tpl.template) {
      // Keep descriptor's exact JSON field names when available, while pre-filling E6 coords if present
      const { latE6, lngE6 } = latLngE6(latEl, lngEl);
      const merged = structuredClone(tpl.template);
      fillKnownCoords(merged, latE6, lngE6);
      payloadEl.value = JSON.stringify(merged, null, 2);
      persist();
    }
  });

  function fillKnownCoords(obj, latE6, lngE6) {
    if (!obj || typeof obj !== "object" || Array.isArray(obj)) return;
    for (const key of Object.keys(obj)) {
      const lower = key.toLowerCase();
      if (lower === "latitudee6" || lower === "late6") obj[key] = latE6;
      else if (lower === "longitudee6" || lower === "lnge6") obj[key] = lngE6;
      else if (obj[key] && typeof obj[key] === "object") fillKnownCoords(obj[key], latE6, lngE6);
    }
  }

  function currentCopyText() {
    if (!lastResult) return "";
    const respMsg = lastResult.decoded?.response;
    switch (currentRespTab) {
      case "tree":
      case "json":
        if (respMsg && respMsg.json !== undefined) return JSON.stringify(respMsg.json, null, 2);
        return JSON.stringify(lastResult.decoded ?? lastResult, null, 2);
      case "text":
        return respMsg?.text || "(empty response)";
      case "base64":
        return lastResult.response_base64 || "";
      case "hex":
        return lastResult.response_hex || "";
      default:
        return "";
    }
  }

  function renderResponseOutput() {
    if (!lastResult) {
      respEmptyEl.hidden = false;
      respToolsEl.hidden = true;
      richOutputEl.hidden = true;
      outputEl.hidden = true;
      copyBtn.disabled = true;
      return;
    }
    respEmptyEl.hidden = true;
    copyBtn.disabled = false;

    const detail = lastResult.decoded;
    const isRichTab = currentRespTab === "tree" || currentRespTab === "json" || currentRespTab === "text";

    if (isRichTab && detail && (detail.response || detail.request)) {
      respToolsEl.hidden = currentRespTab !== "tree";
      typesToggleEl.checked = Boolean(prefs.types);
      outputEl.hidden = true;
      richOutputEl.hidden = false;
      richOutputEl.classList.toggle("no-types", !prefs.types);

      const context = { terms: [], matcher: null, matchesOnly: false };
      const fakeTab = { view: currentRespTab, sectionState: senderSectionState };
      const inner = detail.proxy || detail;
      const sections = [];
      if (inner.request) sections.push(makeSection(fakeTab, "Request", inner.request, false, context));
      if (inner.response) sections.push(makeSection(fakeTab, "Response", inner.response, true, context));
      if (detail.proxy) {
        if (detail.request) sections.push(makeSection(fakeTab, "Proxy request", detail.request, false, context));
        if (detail.response) sections.push(makeSection(fakeTab, "Proxy response", detail.response, false, context));
      }
      richOutputEl.replaceChildren(...sections);
      richOutputEl.scrollTop = 0;
      return;
    }

    respToolsEl.hidden = true;
    richOutputEl.hidden = true;
    outputEl.hidden = false;
    const rawText = currentCopyText() || "(empty)";
    if (currentRespTab === "tree" || currentRespTab === "json") {
      outputEl.className = "sender-output code";
      outputEl.innerHTML = highlightCode(rawText, JSON_SYNTAX[0], JSON_SYNTAX[1], []);
    } else {
      outputEl.className = "sender-output";
      outputEl.textContent = rawText;
    }
  }

  function renderResult(res) {
    lastResult = res;
    statusBadgeEl.hidden = false;
    statusBadgeEl.className = "sender-status-badge " + (res.ok ? "ok" : "bad");
    statusBadgeEl.textContent = res.ok ? "OK" : "ERROR";

    const statParts = [];
    if (res.method) {
      statParts.push(res.method_name ? `${res.method_name} (${res.method})` : `#${res.method}`);
    }
    if (res.rpc_status_name) statParts.push(res.rpc_status_name);
    if (typeof res.elapsed_ms === "number") statParts.push(`${res.elapsed_ms} ms`);
    if (typeof res.response_size === "number") statParts.push(`${res.response_size} B`);
    respStatsEl.textContent = statParts.join(" · ");

    const errMsg = res.error || res.mitm_error || "";
    if (errMsg) {
      respErrorEl.hidden = false;
      respErrorEl.textContent = errMsg;
    } else {
      respErrorEl.hidden = true;
      respErrorEl.textContent = "";
    }

    renderResponseOutput();
  }

  function renderHistory() {
    if (!historyItems.length) {
      historyWrapEl.hidden = true;
      return;
    }
    historyWrapEl.hidden = false;
    historyListEl.replaceChildren(
      ...historyItems.map((item, idx) => {
        const btn = document.createElement("button");
        btn.type = "button";
        btn.className = "mini sender-history-item " + (item.res.ok ? "ok" : "bad");
        btn.dataset.idx = String(idx);
        const label = item.res.method_name || `#${item.req.method}`;
        btn.textContent = `${item.time} · ${label} (${item.res.elapsed_ms ?? 0}ms)`;
        return btn;
      }),
    );
  }

  historyListEl.addEventListener("click", (event) => {
    const btn = /** @type {HTMLElement | null} */ (event.target)?.closest("[data-idx]");
    if (!btn) return;
    const item = historyItems[Number(btn.getAttribute("data-idx"))];
    if (!item) return;
    methodIdEl.value = String(item.req.method);
    syncMethodSearchFromId(item.req.method);
    setFormat(item.req.payload_format || "json");
    payloadEl.value = item.req.payload || "";
    renderResult(item.res);
  });

  copyBtn.addEventListener("click", () => {
    const text = currentCopyText();
    if (!text) return;
    copy(text, `response (${currentRespTab})`);
  });

  async function sendRequest() {
    if (sending) return;
    const method = Number(methodIdEl.value);
    if (!method || method <= 0) {
      toast("Enter a valid method ID");
      methodIdEl.focus();
      return;
    }
    const endpoint = currentTarget === "zygarde" ? zygardeUrlEl.value.trim() : endpointEl.value.trim();
    const agentId = selectedAgentId.trim();
    if (currentTarget === "rotom" && !endpoint) {
      toast("Enter a Rotom WebSocket endpoint");
      endpointEl.focus();
      return;
    }
    if (currentTarget === "zygarde" && !endpoint) {
      toast("Enter a Zygarde HTTP URL");
      zygardeUrlEl.focus();
      return;
    }
    if (currentTarget === "mitm" && !agentId && connectedAgents.length === 0) {
      toast("No MITM device connected");
      return;
    }

    persist();
    sending = true;
    sendBtn.disabled = true;
    sendLabelEl.textContent = "Sending…";

    const reqBody = {
      target: currentTarget,
      agent_id: agentId,
      move: moveEl.checked,
      endpoint,
      secret: secretEl.value,
      worker_id: workerEl.value.trim(),
      device_id: deviceEl.value.trim(),
      lat: parseFloat(latEl.value) || 0,
      lng: parseFloat(lngEl.value) || 0,
      method,
      payload_format: currentFormat,
      payload: payloadEl.value,
      timeout_sec: parseInt(timeoutEl.value, 10) || 20,
      inject_into_log: injectEl.checked,
    };

    try {
      const response = await fetch("api/sender/send", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(reqBody),
      });
      if (response.status === 401) {
        location.assign("login");
        return;
      }
      const data = await response.json();
      renderResult(data);

      const now = new Date();
      const hh = String(now.getHours()).padStart(2, "0");
      const mm = String(now.getMinutes()).padStart(2, "0");
      const ss = String(now.getSeconds()).padStart(2, "0");
      historyItems.unshift({ req: reqBody, res: data, time: `${hh}:${mm}:${ss}` });
      if (historyItems.length > 10) historyItems.pop();
      renderHistory();

      if (data.ok) {
        toast(reqBody.inject_into_log ? "Sent & recorded in Traffic log" : "Request sent");
      }
    } catch (err) {
      renderResult({
        ok: false,
        method,
        error: err instanceof Error ? err.message : String(err),
      });
    } finally {
      sending = false;
      sendBtn.disabled = false;
      sendLabelEl.textContent = "Send Request";
    }
  }

  sendBtn.addEventListener("click", () => void sendRequest());
  senderView.addEventListener("keydown", (event) => {
    if ((event.ctrlKey || event.metaKey) && event.key === "Enter") {
      event.preventDefault();
      void sendRequest();
    }
  });
}
