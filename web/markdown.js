// Small, safe Markdown: everything is escaped first, and pictures are never loaded.
"use strict";
function markdown(src) {
  const esc = s => s.replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;").replace(/"/g, "&quot;");
  const inline = s => {
    const keep = [];
    const hold = h => "\u0000" + (keep.push(h) - 1) + "\u0000";
    s = s.replace(/\u0000/g, "").replace(/`([^`]+)`/g, (_, c) => hold("<code>" + esc(c) + "</code>"));
    s = s.replace(/!?\[([^\]]+)\]\((https?:\/\/[^\s)]+)\)/g, (_, t, u) => hold(`<a href="${esc(u)}" target="_blank" rel="noopener noreferrer">${esc(t)}</a>`));
    s = s.replace(/https?:\/\/[^\s<>"')\]\u0000]+[^\s<>"')\].,;:!?\u0000]/g, u => hold(`<a href="${esc(u)}" target="_blank" rel="noopener noreferrer">${esc(u)}</a>`));
    s = esc(s)
      .replace(/\*\*(.+?)\*\*/g, "<strong>$1</strong>").replace(/__(.+?)__/g, "<strong>$1</strong>")
      .replace(/(^|[^*\w])\*([^*\s][^*]*?)\*(?![*\w])/g, "$1<em>$2</em>").replace(/~~(.+?)~~/g, "<del>$1</del>");
    while (/\u0000\d+\u0000/.test(s)) s = s.replace(/\u0000(\d+)\u0000/g, (_, i) => keep[i]);
    return s;
  };
  const lines = src.replace(/\r/g, "").split("\n");
  const item = /^(\s*)([-*+•]|\d+[.)])\s+(.*)$/;
  let i = 0;
  const list = indent => {
    const ordered = /\d/.test(lines[i].match(item)[2]);
    let html = ordered ? `<ol start="${parseInt(lines[i].match(item)[2])}">` : "<ul>";
    while (i < lines.length) {
      const m = lines[i].match(item);
      if (!m) {
        if (!lines[i].trim() && lines[i + 1] && (lines[i + 1].match(item) || [])[1]?.length >= indent) { i++; continue; }
        if (lines[i].trim() && /^\s+/.test(lines[i])) { html = html.replace(/<\/li>$/, "") + "<br>" + inline(lines[i++].trim()) + "</li>"; continue; }
        break;
      }
      if (m[1].length < indent || (m[1].length <= indent + 1 && /\d/.test(m[2]) !== ordered)) break;
      if (m[1].length > indent + 1) { html = html.replace(/<\/li>$/, "") + list(m[1].length) + "</li>"; continue; }
      html += "<li>" + inline(m[3]) + "</li>"; i++;
    }
    return html + (ordered ? "</ol>" : "</ul>");
  };
  const cells = l => l.trim().replace(/^\||\|$/g, "").split("|").map(c => inline(c.trim()));
  let out = "";
  while (i < lines.length) {
    const l = lines[i];
    let m;
    if ((m = l.match(/^\s*(```|~~~)/))) {
      const code = []; i++;
      while (i < lines.length && !lines[i].trim().startsWith(m[1])) code.push(lines[i++]);
      i++;
      out += `<pre><button type="button" class="copycode">Copy</button><code>${esc(code.join("\n"))}</code></pre>`;
    } else if (!l.trim()) i++;
    else if ((m = l.match(/^(#{1,6})\s+(.*)/))) { const n = Math.min(3, m[1].length); out += `<h${n}>${inline(m[2])}</h${n}>`; i++; }
    else if (/^\s*([-*_])(\s*\1){2,}\s*$/.test(l)) { out += "<hr>"; i++; }
    else if (/^\s*>/.test(l)) {
      const q = [];
      while (i < lines.length && /^\s*>/.test(lines[i])) q.push(lines[i++].replace(/^\s*>\s?/, ""));
      out += "<blockquote>" + markdown(q.join("\n")) + "</blockquote>";
    } else if (l.includes("|") && /^\s*\|?\s*:?-+:?\s*(\|\s*:?-+:?\s*)*\|?\s*$/.test(lines[i + 1] || "") && lines[i + 1].includes("|")) {
      out += '<div class="table"><table><tr>' + cells(l).map(c => `<th>${c}</th>`).join("") + "</tr>"; i += 2;
      while (i < lines.length && lines[i].includes("|")) out += "<tr>" + cells(lines[i++]).map(c => `<td>${c}</td>`).join("") + "</tr>";
      out += "</table></div>";
    } else if (item.test(l)) out += list(l.match(item)[1].length);
    else {
      const p = [];
      do p.push(inline(lines[i++].trim())); while (i < lines.length && lines[i].trim() && !/^\s*(```|~~~|#{1,6}\s|>)/.test(lines[i]) && !item.test(lines[i]));
      out += "<p>" + p.join("<br>") + "</p>";
    }
  }
  return out;
}
if (typeof module !== "undefined") module.exports = markdown;
