"use strict";
const $ = s => document.querySelector(s), $$ = s => [...document.querySelectorAll(s)];
const el = (tag, props = {}, ...kids) => { const e = Object.assign(document.createElement(tag), props); e.append(...kids); return e; };
let state, chatID = "", busy = null, attached = [], starter = null, gone = false;

const starters = [
  ["Write an email", "Tell me who it is for and what it should say", "Write a clear, friendly email. Give a subject line and the body, ready to send. Details: "],
  ["Fix my writing", "Paste your text here", "Correct the spelling, grammar and flow of this text. Keep my meaning and tone. Show the corrected text first, then a short list of what changed. Text:\n"],
  ["Summarize", "Paste text, or add a file", "Summarize this in a few plain sentences, then list the key points and anything I need to do. "],
  ["Explain simply", "What would you like explained?", "Explain this in plain words with an everyday example: "],
  ["Translate", "Say which language, then paste the text", "Translate the following. Give only the translation, then a short note if anything is ambiguous. "],
  ["Search the web", "What do you want to know?", "Search the web and answer with links to your sources: "],
  ["Plan meals", "How many people, what they like, any allergies", "Make a simple meal plan with a grouped shopping list. Details: "],
  ["Plan a trip", "Where, when, and what you enjoy", "Plan a day by day trip. Check the weather if the dates are within 5 days. Details: "],
  ["Describe a picture", "Add a picture and ask about it", "Look at the picture and describe what matters in it. "],
  ["Work out numbers", "Such as: split 184.50 between 5 with a 15% tip", "Work this out with the calculator and show the steps briefly: "],
  ["Brainstorm ideas", "What do you need ideas for?", "Give me ten varied ideas, then say which one you would pick and why: "],
  ["Help with code", "Paste code or describe what you need", "Help with this code. Explain briefly and give complete, working code: "],
];

// tell passes a word to the Mac app's own window, when there is one.
const tell = word => window.webkit?.messageHandlers?.goblin?.postMessage(word);
async function copy(text) {
  try { await navigator.clipboard.writeText(text); } catch {
    const t = el("textarea", { value: text }); document.body.append(t); t.select();
    const ok = document.execCommand("copy"); t.remove();
    if (!ok) throw new Error("Copying did not work. Select the text and press Command C");
  }
  toast("Copied");
}

async function api(path, body, method) {
  const r = await fetch("/api/" + path, body === undefined && !method ? {} : { method: method || "POST", body: body instanceof Blob ? body : JSON.stringify(body ?? {}) });
  const j = await r.json();
  if (!r.ok) throw new Error(j.error || "Something went wrong");
  return j;
}
let toastTimer;
function toast(t) { const e = $("#toast"); e.textContent = t; e.classList.add("on"); clearTimeout(toastTimer); toastTimer = setTimeout(() => e.classList.remove("on"), 6000); }
const guard = f => async (...a) => { try { await f(...a); } catch (e) { toast(e.message); } };
const gb = n => (n >= 10 ? Math.round(n) : Math.round(n * 10) / 10) + " GB";

function specs(node) {
  const h = state.hardware, os = { darwin: "macOS", windows: "Windows", linux: "Linux" }[h.os] || h.os;
  const rows = [["Computer", `${os} ${h.osVersion}`], ["Processor", `${h.cpu}, ${h.cores} cores`], ["Memory", gb(h.ramGB)],
    ["Graphics", h.gpu ? h.gpu + (h.vramGB ? `, ${gb(h.vramGB)}` : "") : "Not used, runs on the processor"], ["Free space", gb(h.diskFreeGB)]];
  node.replaceChildren(...rows.flatMap(([a, b]) => [el("dt", { textContent: a }), el("dd", { textContent: b })]));
}

function left(s) {
  if (!s.rate || !s.total) return "";
  const m = (s.total - s.done) / s.rate / 60;
  return m < 1 ? ", less than a minute left" : m < 90 ? `, about ${Math.round(m)} min left` : `, about ${Math.round(m / 60)} hours left`;
}

function foundLine(f) {
  const n = f.models.filter(m => !m.why).length;
  return [f.harnesses.map(h => h.name).join(", "), n ? `${n} model${n > 1 ? "s" : ""} you can use here` : "No models this app can use"].filter(Boolean).join(". ") + ".";
}
let othersKey = "";
function drawOthers(hide) {
  const rows = (state.found?.models || []).filter(m => !m.why && m.id !== state.reuse?.id);
  const down = state.reuse && state.pick && state.pick.name !== state.reuse.name && !state.problem ? state.pick : null, key = JSON.stringify([rows, down]);
  $("#others").hidden = hide || !(rows.length || down);
  if (key === othersKey) return;
  othersKey = key;
  const row = (name, about, body) => el("div", { className: "model" }, el("div", {}, el("strong", { textContent: name }), el("p", { textContent: about })),
    el("button", { textContent: "Use", onclick: guard(async () => { await api("setup", body); soon(); }) }));
  $("#otherList").replaceChildren(
    ...(down ? [row(down.name, `${down.about} Downloads ${gb(down.sizeGB)}.`, { tag: down.tag })] : []),
    ...rows.map(m => row(m.name, `From ${m.from}, ${gb(m.sizeGB)}, no download.${m.fits ? "" : " May be slow or too big for this computer."}`, { id: m.id })));
}

function drawSetup() {
  const s = state.setup, active = ["engine", "model", "test"].includes(s.phase), pick = state.pick;
  specs($("#specs"));
  const f = state.found, use = state.reuse;
  $("#here").hidden = f && !f.harnesses.length && !f.models.length;
  $("#here").replaceChildren(...(!f ? ["Looking for AI models and tools you already have…"] : [el("b", { textContent: "Already on this computer" }), foundLine(f)]));
  $("#choice").replaceChildren(...(use ? [el("b", { textContent: `Best match: ${use.name}` }), `You already have this model from ${use.from}, so it doesn't need to be downloaded.`] : !f ? [] : (state.problem && s.phase === "new" ? [el("span", { className: "error", textContent: state.problem })] :
    pick ? [el("b", { textContent: `Best match: ${pick.name}` }), state.downloaded ? `${pick.about} It is already downloaded.` : `${pick.about} The download is about ${gb(pick.sizeGB)}, plus the AI engine.`] : [])));
  $("#scanCard").hidden = active;
  $("#progress").hidden = !active;
  $("#setupTitle").textContent = active ? "Setting up your AI" : s.phase === "starting" ? "Waking up your AI" : "Your own AI, on this computer";
  $("#setupLead").textContent = active ? "You can keep using your computer. Leave this window open." : "Private, free to use, and it keeps working without internet once it is set up.";
  $("#go").hidden = active || s.phase === "starting";
  $("#go").disabled = !f || (!!state.problem && s.phase === "new");
  drawOthers(active || s.phase === "starting");
  $("#go").textContent = s.phase === "error" ? "Continue" : "Set up my AI";
  $("#pause").hidden = !active; $("#setupRestart").hidden = !(s.phase === "error" || s.phase === "starting" || (s.phase === "new" && state.used));
  $("#setupError").hidden = !s.error; $("#setupError").textContent = s.error || "";
  if (!active) return;
  const order = ["engine", "model", "test"], at = order.indexOf(s.phase);
  $$(".steps li").forEach((li, i) => li.className = i < at ? "done" : i === at ? "now" : "");
  $("[data-step=model]").textContent = s.reused ? "Connect your model" : "Download your model";
  const known = s.total > 0 && s.done < s.total;
  $(".bar").classList.toggle("wait", !known);
  $("#barFill").style.width = known ? 100 * s.done / s.total + "%" : "";
  $("#progressText").textContent = (s.note ? s.note + " " : "") + (known ? `${gb(s.done / 1e9)} of ${gb(s.total / 1e9)}${left(s)}` :
    s.phase === "test" ? "Asking it a first question. This can take a minute." : s.reused ? "Connecting the model you already have…" : s.total ? "Checking the download…" : "Connecting…");
}

let shown = "", timer, round;
async function refresh() {
  try { state = await api("state"); } catch {
    if (!gone) { gone = true; toast("Desk Goblin is closed. Open it again from its icon."); }
    timer = setTimeout(refresh, 5000); return;
  }
  if (gone || (round !== undefined && round !== state.round)) return location.reload(); // started over, perhaps in another tab
  round = state.round;
  const s = state.setup, inSetup = !(s.phase === "ready" || s.switch);
  $("#setup").hidden = !inSetup; $("#app").hidden = inSetup;
  if (inSetup) drawSetup();
  else {
    const line = s.switch ? `Getting ${s.model.name}: ${s.total ? Math.floor(100 * s.done / s.total) + "%" : s.phase === "test" ? "testing" : "starting"}` :
      state.model ? `${state.model.name}${state.speed ? `, about ${Math.round(state.speed * 0.75)} words a second` : ""}` : "";
    $("#modelLine").textContent = line;
    if (shown !== s.phase + s.note) {
      if (s.note && s.phase === "ready") toast(s.note);
      if (!shown || inSetup !== lastSetup) { loadChats(); $("#input").focus(); }
      if (!$("#view-settings").hidden) drawSettings();
    }
  }
  lastSetup = inSetup; shown = s.phase + s.note;
  timer = setTimeout(refresh, ["ready", "new", "error"].includes(s.phase) && state.found ? 15000 : 700);
}
let lastSetup = true;

$("#go").onclick = guard(async () => { $("#go").disabled = true; try { await api("setup", { tag: "" }); } finally { $("#go").disabled = false; } soon(); });
$("#pause").onclick = guard(() => api("setup/pause", {}));
function soon() { clearTimeout(timer); refresh(); }

function view(name) {
  $$(".view").forEach(v => v.hidden = v.id !== "view-" + name);
  $$("nav button").forEach(b => b.classList.toggle("on", b.dataset.view === name));
  $("#side").classList.remove("open");
  if (name === "life") drawLife(); if (name === "settings") drawSettings();
}
$$("nav button").forEach(b => b.onclick = () => view(b.dataset.view));
$("#menu").onclick = e => { e.stopPropagation(); $("#side").classList.add("open"); };
$("#app").addEventListener("click", e => { if (!e.target.closest("aside")) $("#side").classList.remove("open"); });

async function loadChats() {
  const list = await api("chats");
  $("#chats").replaceChildren(...list.map(c => el("div", { className: "chatlink" + (c.id === chatID ? " on" : "") },
    el("button", { textContent: c.title, title: c.title, onclick: guard(() => openChat(c.id)) }),
    el("button", { textContent: "×", className: "x", ariaLabel: "Delete chat " + c.title, onclick: guard(async () => {
      if (!await choose("Delete this chat?", c.title, [["Delete", true, "danger"], ["Keep", false]])) return;
      await api("chats/" + c.id, undefined, "DELETE"); if (c.id === chatID) newChat(); loadChats();
    }) }))));
}
function newChat() { if (busy) busy.abort(); chatID = ""; $("#messages").replaceChildren(); $("#home").hidden = false; view("chat"); setStarter(null); $("#input").focus(); loadChats(); }
$("#newChat").onclick = newChat;

async function openChat(id) {
  if (busy) busy.abort();
  const c = await api("chats/" + id);
  chatID = id; view("chat"); $("#home").hidden = true; $("#messages").replaceChildren();
  for (const m of c.messages) {
    if (m.role === "user") addUser(m.content, m.files || [], m.images || []);
    else { const a = addReply(); for (const t of m.tools || []) a.tool({ id: Math.random(), label: t.label, state: t.ok ? "done" : "failed", result: t.result }); a.text(m.content); a.finish(); }
  }
  $("#log").scrollTop = 1e9; loadChats();
}

function addUser(text, files, images) {
  const m = el("div", { className: "msg user" });
  images.forEach(i => m.append(el("img", { src: "data:image/*;base64," + i, alt: "Your picture" })));
  files.forEach(f => m.append(el("div", { className: "muted small", textContent: "File: " + f.name })));
  m.append(text); $("#messages").append(m);
}

function addReply() {
  const tools = el("div"), think = el("details", { className: "tool", hidden: true }, el("summary", { textContent: "Thinking" }), el("pre")),
    body = el("div", { className: "body" }), wait = el("p", { className: "waiting", textContent: "Working on it…" }), acts = el("div", { className: "acts", hidden: true });
  const root = el("div", { className: "msg" }, tools, think, body, wait, acts), rows = {};
  $("#messages").append(root);
  let src = "", due = 0;
  const log = $("#log"), stick = f => { const s = log.scrollHeight - log.scrollTop - log.clientHeight < 80; f(); if (s) log.scrollTop = 1e9; };
  const draw = () => { due = 0; stick(() => body.innerHTML = markdown(src)); };
  return {
    text(t) { src += t; if (src.trim()) wait.hidden = true; due ||= setTimeout(draw, 60); },
    think(t) { think.hidden = false; think.lastChild.textContent += t; wait.textContent = "Thinking it through…"; },
    tool(t) {
      stick(() => {
        const r = rows[t.id] ||= tools.appendChild(el("details", { className: "tool" }, el("summary"), el("pre")));
        r.className = "tool " + t.state; r.firstChild.textContent = t.label; r.lastChild.textContent = t.result || "";
      });
    },
    notice(t) { stick(() => root.insertBefore(el("p", { className: "muted small", textContent: t }), acts)); },
    error(t) { stick(() => root.insertBefore(el("p", { className: "error", textContent: t }), acts)); },
    finish() {
      clearTimeout(due); draw(); wait.hidden = true;
      $$(".acts .again").forEach(b => b.remove());
      acts.replaceChildren(
        el("button", { type: "button", textContent: "Copy", hidden: !src, onclick: guard(() => copy(src.trim())) }),
        el("button", { type: "button", textContent: "Read aloud", hidden: !src || !window.speechSynthesis, onclick: () => speak(body.innerText) }),
        el("button", { type: "button", className: "again", textContent: "Try again", onclick: () => { if (!busy) { root.remove(); ask({ id: chatID, retry: true }); } } }));
      acts.hidden = false;
    },
  };
}

function speak(t) {
  const s = speechSynthesis;
  if (s.speaking) return s.cancel();
  // Only voices on this computer, so the text is never sent away.
  const v = s.getVoices().filter(v => v.localService);
  if (!v.length) return toast("This computer has no built-in voice to read with");
  const u = new SpeechSynthesisUtterance(t);
  u.voice = v.find(x => x.lang === navigator.language) || v.find(x => x.lang.startsWith(navigator.language.slice(0, 2))) || v[0];
  s.speak(u);
}

document.addEventListener("click", guard(async e => {
  if (e.target.classList?.contains("copycode")) await copy(e.target.nextSibling.textContent);
}));

function choose(question, detail, options) {
  return new Promise(done => {
    const d = $("#ask"); d.querySelector("h2").textContent = question;
    d.querySelector("pre").textContent = detail; d.querySelector("pre").hidden = !detail;
    // Answer only once the box has really closed. The browser reports that a moment
    // late, and a second question asked before then would be cancelled by it.
    let answer = options.at(-1)[1];
    const end = v => { answer = v; d.close(); };
    d.querySelector(".row").replaceChildren(...options.map(([t, v, c]) => el("button", { type: "button", textContent: t, className: c || "", onclick: () => end(v) })));
    d.onclose = () => done(answer);
    d.showModal();
    d.querySelector(".row").lastChild.focus(); // a stray Enter must not agree to anything
  });
}

async function ask(req) {
  if (busy) return;
  const ctl = busy = new AbortController(), a = addReply();
  $("#send").textContent = "Stop"; $("#log").scrollTop = 1e9;
  try {
    const r = await fetch("/api/chat", { method: "POST", body: JSON.stringify({ ...req, think: $("#think").checked }), signal: ctl.signal });
    if (!r.ok) throw new Error((await r.json()).error);
    const rd = r.body.pipeThrough(new TextDecoderStream()).getReader();
    let buf = "", ended = false;
    for (;;) {
      const { value, done } = await rd.read(); if (done) break;
      buf += value;
      const lines = buf.split("\n"); buf = lines.pop();
      for (const l of lines) {
        const e = JSON.parse(l);
        if (e.type === "chat") { chatID = e.id; loadChats(); }
        else if (e.type === "ask") {
          let d = e.detail; try { d = Object.values(JSON.parse(d)).join("\n"); } catch { /* show as is */ }
          choose(e.question, d, [["Allow", "yes", "primary"], ...(e.chat ? [["Allow in this chat", "chat"]] : []), ["Don't allow", "no"]]).then(v => api("confirm", { id: e.id, answer: v })).catch(() => {});
        } else if (e.type === "asked") { if ($("#ask").open) $("#ask").close(); }
        else if (e.type === "done") ended = true;
        else if (e.type === "error") { ended = true; a.error(e.text); }
        else a[e.type]?.(e.type === "tool" ? e : e.text);
      }
    }
    if (!ended) a.error("The answer was cut off. Try again.");
  } catch (e) {
    if (e.name === "AbortError") { a.notice("Stopped."); if ($("#ask").open) $("#ask").close(); }
    else a.error(e instanceof TypeError ? "The app is not answering. Open Desk Goblin again from its icon." : e.message);
  }
  if (busy === ctl) { busy = null; $("#send").textContent = "Send"; }
  a.finish(); loadChats();
}

function setStarter(s) {
  starter = s; $("#starterBar").hidden = !s;
  if (s) $("#starterBar span").textContent = s[0];
  $("#input").placeholder = s ? s[1] : "Ask anything, or drop in a file"; $("#input").focus();
}
$("#starterBar button").onclick = () => setStarter(null);
$("#starters").append(...starters.map(s => el("button", { type: "button", textContent: s[0], onclick: () => { setStarter(s); if (s[0] === "Describe a picture") $("#file").click(); } })));

const input = $("#input");
const grow = () => { input.style.height = "auto"; input.style.height = input.scrollHeight + "px"; };
input.oninput = grow;
input.onkeydown = e => { if (e.key === "Enter" && !e.shiftKey && !e.isComposing) { e.preventDefault(); if (!busy) $("#composer").requestSubmit(); } };
$("#composer").onsubmit = e => {
  e.preventDefault();
  if (busy) return busy.abort();
  if (attached.some(a => a.loading)) return toast("Still reading your file");
  let text = input.value.trim();
  if (!text && !attached.length) return;
  const title = starter ? starter[0] + (text ? ": " + text : "") : text;
  if (starter) text = starter[2] + text;
  if (!text) text = "Tell me about this.";
  const files = attached.filter(a => a.text !== undefined).map(({ name, text }) => ({ name, text })), images = attached.filter(a => a.image).map(a => a.image);
  $("#home").hidden = true; addUser(text, files, images);
  input.value = ""; grow(); attached = []; drawAttached(); setStarter(null);
  ask({ id: chatID, text, title, files, images });
};

function drawAttached() {
  $("#attached").replaceChildren(...attached.map(a => el("span", { className: "chip" }, a.name + (a.loading ? " (reading…)" : ""),
    el("button", { type: "button", textContent: "×", ariaLabel: "Remove " + a.name, onclick: () => { attached = attached.filter(x => x !== a); drawAttached(); } }))));
}
async function shrink(file) {
  const img = await createImageBitmap(file, { imageOrientation: "from-image" }).catch(() => { throw new Error("That picture type can't be opened. Try JPG or PNG."); });
  const k = Math.min(1, 1280 / Math.max(img.width, img.height)), c = el("canvas", { width: Math.round(img.width * k), height: Math.round(img.height * k) }), g = c.getContext("2d");
  g.fillStyle = "#fff"; g.fillRect(0, 0, c.width, c.height); g.drawImage(img, 0, 0, c.width, c.height);
  return c.toDataURL("image/jpeg", .88).split(",")[1];
}
async function addFiles(list) {
  for (const f of list) {
    const a = { name: f.name || "Picture", loading: true }; attached.push(a); drawAttached();
    try {
      if (f.type.startsWith("image/")) a.image = await shrink(f);
      else a.text = (await api("file?name=" + encodeURIComponent(f.name), f)).text;
      a.loading = false;
    } catch (e) { attached = attached.filter(x => x !== a); toast(`${a.name}: ${e.message}`); }
    drawAttached();
  }
}
$("#attach").onclick = () => $("#file").click();
$("#file").onchange = e => { addFiles([...e.target.files]); e.target.value = ""; };
addEventListener("dragover", e => { e.preventDefault(); $("#composer").classList.add("drop"); });
addEventListener("dragleave", e => { if (!e.relatedTarget) $("#composer").classList.remove("drop"); });
addEventListener("drop", e => { e.preventDefault(); $("#composer").classList.remove("drop"); if (!$("#app").hidden) { view("chat"); addFiles([...e.dataTransfer.files]); } });
input.onpaste = e => { const f = [...e.clipboardData.files]; if (f.length && !e.clipboardData.getData("text")) { e.preventDefault(); addFiles(f); } };

const life = guard(async b => drawLife(await api("life", b)));
async function drawLife(l) {
  l ||= await api("life");
  const row = (kind, x, body, lead) => el("li", {}, ...(lead ? [lead] : []), body, el("button", { textContent: "×", ariaLabel: "Remove " + x.text, onclick: () => life({ kind, action: "remove", id: x.id }) }));
  const span = (t, c = "") => el("span", { textContent: t, className: c });
  const fill = (id, rows) => $(id).replaceChildren(...rows);
  fill("#todos", l.todos.map(t => row("todo", t, span(t.text, t.done ? "did" : ""), el("input", { type: "checkbox", checked: t.done, ariaLabel: t.text, onchange: () => life({ kind: "todo", action: "toggle", id: t.id }) }))));
  fill("#reminders", l.reminders.map(r => row("reminder", r, span(`${r.text}\n${new Date(r.at).toLocaleString([], { dateStyle: "medium", timeStyle: "short" })}`, r.sent ? "did" : ""))));
  fill("#notes", l.notes.toReversed().map(n => row("note", n, span(n.text))));
  fill("#memory", l.memory.map(n => row("memory", n, span(n.text))));
}
$$("[data-add]").forEach(f => f.onsubmit = async e => {
  e.preventDefault(); const [t, at] = f.querySelectorAll("input");
  await life({ kind: f.dataset.add, action: "add", text: t.value, ...(at ? { at: new Date(at.value).toISOString() } : {}) }); f.reset();
});

async function drawSettings() {
  specs($("#specs2")); $("#saveFolder").textContent = "Documents the AI makes for you are saved in " + state.saveFolder; $("#version").textContent = "Version " + state.version;
  const list = await api("models"), changing = state.setup.switch;
  $("#harnesses").replaceChildren(...(state.found?.harnesses.length ? state.found.harnesses.map(h => el("div", { className: "model" }, el("div", {}, el("strong", { textContent: h.name }), el("p", { textContent: h.kind + (h.running ? ", running now" : "") })))) :
    [el("p", { className: "muted", textContent: state.found ? "None found." : "Looking…" })]));
  $("#models").replaceChildren(...list.map(m => el("div", { className: "model" },
    el("div", {}, el("strong", { textContent: m.name + (m.best ? " (best match)" : "") }), el("p", { textContent: `${m.about} ${gb(m.sizeGB)}.` + (m.here && !m.id && !m.installed ? ` You already have it from ${m.here}.` : "") + (m.why ? " " + m.why : m.fits ? "" : m.id ? " May be slow or too big for this computer." : " Likely too big for this computer.") })),
    ...(m.why ? [] : m.current ? [el("span", { textContent: "In use" })] : [
      ...(m.installed ? [el("button", { textContent: "Remove", disabled: changing, onclick: guard(async () => { await api("models?tag=" + encodeURIComponent(m.tag), undefined, "DELETE"); drawSettings(); }) })] : []),
      el("button", { textContent: m.installed || m.here ? "Use" : "Download and use", disabled: changing || (!m.fits && !m.id), onclick: guard(async () => { await api("setup", m.id ? { id: m.id } : { tag: m.tag }); soon(); toast(`Getting ${m.name}. You can keep chatting.`); }) })]))));
}
$$(".rescan").forEach(b => b.onclick = guard(async () => {
  const all = $$(".rescan"); all.forEach(x => { x.disabled = true; x.textContent = "Scanning…"; }); $("#go").disabled = true;
  try {
    await api("look", {}); state = await api("state");
    const f = state.found, n = f.models.filter(m => !m.why).length;
    toast(`Scan finished: ${f.harnesses.length} AI tool${f.harnesses.length === 1 ? "" : "s"} and ${n} usable model${n === 1 ? "" : "s"} found`);
  } finally { all.forEach(x => { x.disabled = false; x.textContent = "Scan again"; }); $("#go").disabled = false; }
  if ($("#app").hidden) drawSetup(); else await drawSettings();
}));
$$(".restart").forEach(b => b.onclick = guard(async () => {
  const pickd = await choose("Start from the beginning?", "Start brand new: see the app the way a new person does. Erases this app's chats, notes, to-dos, reminders and downloaded models.\n\nKeep my things: only the setup starts over.\n\nEither way, your other AI apps are not touched.",
    [["Start brand new", "erase", "danger"], ["Keep my things", "keep"], ["Cancel", ""]]);
  if (!pickd) return;
  if (pickd === "erase" && !await choose("Erase it all and start brand new?", "This can't be undone. Your AI model may need to download again.", [["Erase and start", true, "danger"], ["Cancel", false]])) return;
  if (busy) busy.abort();
  toast("Starting over…");
  await api("restart", { everything: pickd === "erase" }); location.reload();
}));
$("#quit").onclick = guard(async () => { await api("quit", {}); gone = true; document.body.replaceChildren(el("p", { className: "setup", textContent: "Desk Goblin is closed. You can close this tab." })); tell("quit"); });
$("#remove").onclick = guard(async () => {
  if (!await choose("Delete the AI engine and all models?", "Your chats, notes and to-dos stay. You can set up again at any time.", [["Delete", true, "danger"], ["Keep", false]])) return;
  await api("remove", {}); location.reload();
});
addEventListener("beforeunload", () => window.speechSynthesis?.cancel());
// Icons for the task buttons, then the menu and the add button, in page order.
function drawIcons() {
  const paths = [
    "M3 5H21V19H3ZM3 6L12 13L21 6",
    "M4 20L5 15L17 3L21 7L9 19Z M14 6L18 10",
    "M5 2H15L19 6V22H5ZM9 9H15M9 13H15M9 17H13",
    "M8 17C8 13 5 13 5 9A7 7 0 1 1 19 9C19 13 16 13 16 17ZM10 21H14",
    "M2 5H14M8 2V5M12 5Q10 14 3 16M5 9L11 15M12 21L17 9L22 21M14 17H20",
    "M21 12A9 9 0 1 1 3 12A9 9 0 1 1 21 12M3 12H21M12 3Q4 12 12 21Q20 12 12 3",
    "M4 3V9Q7 14 10 9V3M7 3V21M19 21V3Q14 6 15 14H19",
    "M3 10L21 3L14 21L11 13ZM11 13L21 3",
    "M3 4H21V20H3ZM3 17L9 11L13 15L16 12L21 17M15 8H16",
    "M5 2H19V22H5ZM9 7H15M9 12H10M14 12H15M9 17H10M14 17H15",
    "M10 4Q11 12 19 13Q11 14 10 22Q9 14 1 13Q9 12 10 4ZM19 2V8M16 5H22",
    "M7 6L1 12L7 18M17 6L23 12L17 18M14 3L10 21",
    "M4 4H20V16H10L4 21Z",
    "M5 3H19V21H5ZM9 9L11 11L15 7M9 16H15",
    "M3 7H21M3 17H21M8 4V10M16 14V20",
    "M20 11L11 20A6 6 0 0 1 3 12L13 2A4 4 0 0 1 19 8L9 18A2 2 0 0 1 6 15L15 6",
  ];
  [...$$("#starters button"), ...$$("nav button, #attach")].forEach((b, i) => b.insertAdjacentHTML("afterbegin",
    `<svg aria-hidden="true" viewBox="0 0 24 24" stroke="currentColor" stroke-linecap="round" stroke-linejoin="round" stroke-width="1.8" fill="none"><path d="${paths[i]}"/></svg>`));
}

// A misty forest at sunrise, drawn the same way every time.
function drawVista() {
  let seed = 12;
  const random = () => (seed = 16807 * seed % 2147483647) / 2147483647;
  let svg = '<svg aria-hidden="true" viewBox="0 0 500 142"><circle cx="265" cy="63" r="48" fill="#f7b764"/><path stroke="#636c60" fill="none" stroke-width="2" d="M159 37q6 0 9 5q2-6 9-7M181 25q4 0 6 3q2-4 6-4M339 42q5 0 7 4q2-5 7-5"/>';
  ["#cad5be", "#9bbbab", "#639988", "#377567", "#164f47"].forEach((color, layer) => {
    let hill = "M0 142", trees = "";
    for (let x = 0; x <= 500; x += 2) {
      const edge = Math.abs(x - 250) / 250;
      const y = 75 + 13 * layer + Math.sin(x / 34 + 4 * layer) * (17 - 2 * layer) + 3 * Math.sin(x / 12) + 3 * random() - 25 * edge;
      hill += "L" + x + " " + y;
      if (layer > 1 && random() < .44) {
        trees += `<path transform="translate(${x} ${y + 5}) scale(${(3 + random() ** 3 * (layer - 1) * 24 * edge) / 50})" d="M0-50L-6-27H-4L-10-13H-6L-13 1H13L6-13H10L4-27H6Z"/>`;
      }
    }
    svg += `<g fill="${color}"><path d="${hill}L500 142Z"/>${trees}</g>`;
  });
  $$(".vista").forEach(v => v.innerHTML = svg + "</svg>");
}
drawIcons();
drawVista();
refresh();
