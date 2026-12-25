// Drives the real window on a real Mac: sets up the AI, chats, copies, adds a
// file, then starts over and quits. See .github/workflows/mac.yml.
(async () => {
  const say = (k, v) => window.webkit.messageHandlers.goblin.postMessage(k + ": " + v);
  const wait = ms => new Promise(r => setTimeout(r, ms));
  const until = async (f, s, what) => { for (let i = 0; i < s * 2; i++) { if (f()) return; await wait(500); } throw new Error("waited too long for " + what); };
  const shown = q => { const e = document.querySelector(q); return !!e && e.offsetParent !== null; };
  const press = t => { const b = [...document.querySelectorAll("#ask button")].find(b => b.textContent === t); if (!b) throw new Error("no button " + t); b.click(); };
  const mouse = async e => { e.scrollIntoView({ block: "center" }); await wait(300); const r = e.getBoundingClientRect(); say("click", (r.x + r.width / 2) + " " + (r.y + r.height / 2)); await wait(1200); };
  try {
    await until(() => shown("#go") && !document.querySelector("#go").disabled, 60, "the first screen");
    say("first screen", document.querySelector("#setup").innerText.replace(/\s+/g, " "));
    if (sessionStorage.again) {
      const life = await (await fetch("/api/life")).json(), chats = await (await fetch("/api/chats")).json(), s = await (await fetch("/api/state")).json();
      say("after starting over", JSON.stringify({ notes: life.notes.length, chats: chats.length, configured: s.configured, used: s.used }));
      if (life.notes.length || chats.length || s.configured || s.used) throw new Error("something was left behind");
      say("RESULT", "passed"); await wait(3000);
      await fetch("/api/quit", { method: "POST", body: "{}" }); return window.webkit.messageHandlers.goblin.postMessage("quit");
    }
    say("shot", "first"); await wait(3000);
    document.querySelector("#go").click();
    let last = "";
    await until(() => { const t = document.querySelector("#progressText").textContent, e = document.querySelector("#setupError");
      if (!e.hidden) throw new Error(e.textContent); if (t.slice(0, 12) !== last) { last = t.slice(0, 12); say("setup", t); } return shown("#app"); }, 1200, "setup");
    say("model", document.querySelector("#modelLine").textContent); say("shot", "home"); await wait(3000);
    document.querySelector("#input").value = "Say hello in five words."; document.querySelector("#send").click();
    await until(() => shown(".acts"), 240, "an answer");
    say("answer", document.querySelector("#messages").innerText.replace(/\s+/g, " ").slice(0, 300)); say("shot", "chat"); await wait(3000);
    say("secure page", isSecureContext); await mouse([...document.querySelectorAll(".acts button")].find(b => b.textContent === "Copy"));
    say("copy", document.querySelector("#toast").textContent);
    if (document.querySelector("#toast").textContent !== "Copied") throw new Error("copy did not work");
    await mouse(document.querySelector("#attach")); await until(() => shown("#attached .chip"), 20, "the added file");
    say("file", document.querySelector("#attached").innerText.trim());
    const a = Object.assign(document.createElement("a"), { href: "https://example.com/", target: "_blank", textContent: "x" }); a.style = "position:fixed;left:300px;top:10px;z-index:99"; document.body.append(a); await mouse(a); a.remove(); await wait(1500);
    say("still here after a link", location.host);
    await fetch("/api/life", { method: "POST", body: JSON.stringify({ kind: "note", action: "add", text: "test" }) });
    document.querySelector("nav [data-view=settings]").click(); await wait(1500);
    document.querySelector("#view-settings .restart").click(); await wait(700); press("Start brand new"); await wait(700);
    sessionStorage.again = "1"; say("again", ""); press("Erase and start");
  } catch (e) { say("RESULT", "failed, " + e.message); }
})();
