// The browser end of web3270: a 3270 display station. The BBS passes the
// records of the 3270 data stream through a WebSocket unchanged; this script
// interprets them, keeps the screen buffer and sends the keys back.
"use strict";
(function () {
  const conf = window.WEB3270; // {name, cp: 256 characters, ge: 256 characters}
  const $ = (id) => document.getElementById(id);
  const screen = $("screen");
  const COLS = 80;
  const COLORS = { 0xf1: "#7890f0", 0xf2: "#f04040", 0xf3: "#ff80c0", 0xf4: "#30d040", 0xf5: "#50e0e0", 0xf6: "#f0e040", 0xf7: "#f4f4f4" };
  const toCP = new Map(), toGE = new Map();
  for (let i = 255; i >= 0x40; i--) {
    if (conf.cp[i] !== "\0") toCP.set(conf.cp[i], i);
    if (conf.ge[i] !== "\0") toGE.set(conf.ge[i], i);
  }

  let rows = 24, alt = 24, cells = [], cursor = 0, at = 0;
  let ws = null, locked = true, insert = false, aid = 0x60;
  let note = "";

  // A cell is a character with its colors, or a field attribute.
  const blank = () => ({ c: "", ge: false, color: 0, hl: 0, fa: -1, fcolor: 0, fhl: 0 });
  const wipe = () => { cells = Array.from({ length: rows * COLS }, blank); cursor = 0; at = 0; };
  const size = () => rows * COLS;
  const wrap = (a) => ((a % size()) + size()) % size();

  // The attribute that rules a position: the nearest one before it.
  function fieldOf(a) {
    for (let i = 0; i < size(); i++) {
      const p = wrap(a - i);
      if (cells[p].fa >= 0) return p;
    }
    return -1;
  }
  const guarded = (f) => f >= 0 && (cells[f].fa & 0x20) !== 0;
  const numeric = (f) => f >= 0 && (cells[f].fa & 0x30) === 0x10;

  // --- the data stream from the host ---
  const CODES = (() => {
    const t = [];
    for (let i = 0; i < 64; i++) {
      if (i === 0) t[i] = 0x40;
      else if (i === 0x21) t[i] = 0x61;
      else if (i === 0x30) t[i] = 0xf0;
      else if ((i & 15) >= 1 && (i & 15) <= 9) t[i] = i | 0xc0;
      else t[i] = i | 0x40;
    }
    t[0x10] = 0x50; t[0x20] = 0x60;
    return t;
  })();
  const addr = (a) => (a >= 4096 ? [(a >> 8) & 0x3f, a & 255] : [CODES[(a >> 6) & 63], CODES[a & 63]]);
  const unaddr = (h, l) => ((h & 0xc0) === 0 ? (h << 8) | l : ((h & 63) << 6) | (l & 63));

  function record(b) {
    switch (b[0]) {
      case 0xf1: case 0x01: write(b, false); break;
      case 0xf5: case 0x05: rows = 24; wipe(); write(b, true); break;
      case 0x7e: case 0x0d: rows = alt; wipe(); write(b, true); break;
      case 0x6f: case 0x0f: eraseInput(); break;
      case 0xf2: case 0x02: readBuffer(); break;
      case 0xf6: case 0x06: readModified(aid, false); break;
      case 0x6e: case 0x0e: readModified(aid, true); break;
      case 0xf3: case 0x11: structured(b); break;
    }
    draw();
  }

  function eraseInput() {
    let f = -1, first = -1;
    for (let i = 0; i < size(); i++) {
      if (cells[i].fa >= 0) {
        f = i;
        if (!guarded(f)) { cells[i].fa &= ~1; if (first < 0) first = wrap(i + 1); }
      } else if (!guarded(f)) { cells[i].c = ""; }
    }
    cursor = Math.max(first, 0);
    locked = false;
  }

  function write(b, erased) {
    const wcc = b[1] || 0;
    if (wcc & 1 && !erased) for (const c of cells) if (c.fa >= 0) c.fa &= ~1;
    let color = 0, hl = 0, i = 2;
    at = erased ? 0 : cursor;
    const attribute = (a, type, v) => {
      if (type === 0xc0) a.fa = v; else if (type === 0x41) a.fhl = v === 0xf0 ? 0 : v; else if (type === 0x42) a.fcolor = v;
    };
    const put = (ch, ge) => {
      cells[at] = { c: ch, ge: ge, color: color, hl: hl, fa: -1, fcolor: 0, fhl: 0 };
      at = wrap(at + 1);
    };
    while (i < b.length) {
      const o = b[i++];
      switch (o) {
        case 0x11: at = wrap(unaddr(b[i], b[i + 1])); i += 2; break;
        case 0x13: cursor = at; break;
        case 0x1d: cells[at] = blank(); cells[at].fa = b[i++] & 0x3f; at = wrap(at + 1); color = hl = 0; break;
        case 0x29: {
          const a = blank(); a.fa = 0;
          for (let n = b[i++]; n > 0; n--) { attribute(a, b[i], b[i + 1]); i += 2; }
          a.fa &= 0x3f; cells[at] = a; at = wrap(at + 1); color = hl = 0; break;
        }
        case 0x2c: for (let n = b[i++]; n > 0; n--) { attribute(cells[at], b[i], b[i + 1]); i += 2; } at = wrap(at + 1); break;
        case 0x28:
          if (b[i] === 0) color = hl = 0;
          else if (b[i] === 0x41) hl = b[i + 1] === 0xf0 ? 0 : b[i + 1];
          else if (b[i] === 0x42) color = b[i + 1];
          i += 2; break;
        case 0x05: { // program tab
          let n = 0;
          while (n++ < size() && !(cells[at].fa >= 0 && !(cells[at].fa & 0x20))) at = wrap(at + 1);
          at = wrap(at + 1); break;
        }
        case 0x3c: { // repeat to address
          const to = wrap(unaddr(b[i], b[i + 1])); i += 2;
          let ge = false; if (b[i] === 0x08) { ge = true; i++; }
          const c = b[i] === 0 ? "" : (ge ? conf.ge : conf.cp)[b[i]]; i++;
          do put(c, ge); while (at !== to);
          break;
        }
        case 0x12: { // erase unprotected to address
          const to = wrap(unaddr(b[i], b[i + 1])); i += 2;
          do { if (cells[at].fa < 0 && !guarded(fieldOf(at))) cells[at].c = ""; at = wrap(at + 1); } while (at !== to);
          break;
        }
        case 0x08: put(conf.ge[b[i++]], true); break;
        case 0x00: put("", false); break;
        default: put(o < 0x40 ? " " : conf.cp[o], false);
      }
    }
    if (wcc & 4) bell();
    if (wcc & 2) { locked = false; aid = 0x60; note = ""; }
  }

  function structured(b) {
    for (let i = 1; i + 2 < b.length;) {
      const n = (b[i] << 8) | b[i + 1] || b.length - i;
      if (b[i + 2] === 0x01) { // read partition
        if (b[i + 4] === 0x02 || b[i + 4] === 0x03) query();
        else if (b[i + 4] === 0xf2) readBuffer();
        else if (b[i + 4] === 0xf6) readModified(aid, false);
      } else if (b[i + 2] === 0x40) { // outbound 3270DS
        record(b.slice(i + 4, i + n));
      }
      i += n;
    }
  }

  // The query reply describes this display station.
  function query() {
    const out = [0x88];
    const field = (code, ...data) => out.push((data.length + 4) >> 8, (data.length + 4) & 255, 0x81, code, ...data);
    field(0x80, 0x80, 0x81, 0x85, 0x86, 0x87, 0x88, 0xa6);
    field(0x81, 0x01, 0x00, 0, COLS, 0, alt, 0x01, 0, 10, 2, 229, 0, 2, 0, 111, 9, 12, (COLS * alt) >> 8, (COLS * alt) & 255);
    field(0x85, 0x82, 0x00, 9, 12, 0, 0, 0, 0, 7, 0, 0x00, 0, 0x02, 0xb9, 0x04, 0x17, 1, 0x10, 1, 0x03, 0xc3, 0x01, 0x36);
    field(0x86, 0, 16, 0, 0xf4, 0xf1, 0xf1, 0xf2, 0xf2, 0xf3, 0xf3, 0xf4, 0xf4, 0xf5, 0xf5, 0xf6, 0xf6, 0xf7, 0xf7,
      0xf8, 0xf8, 0xf9, 0xf9, 0xfa, 0xfa, 0xfb, 0xfb, 0xfc, 0xfc, 0xfd, 0xfd, 0xfe, 0xfe, 0xff, 0xff);
    field(0x87, 4, 0, 0xf0, 0xf1, 0xf1, 0xf2, 0xf2, 0xf4, 0xf4);
    field(0x88, 0, 1, 2);
    field(0xa6, 0, 0, 11, 1, 0, 0, COLS, 0, 24, 0, COLS, 0, alt);
    raw(out);
  }

  // --- to the host ---
  function raw(bytes) { if (ws && ws.readyState === 1) ws.send(new Uint8Array(bytes)); }

  function encode(c) {
    if (c.c === "") return [];
    if (c.ge) return [0x08, toGE.get(c.c) || 0x40];
    return [toCP.get(c.c) || 0x6f];
  }

  function readModified(key, all) {
    const out = [key];
    if (!all && (key === 0x6d || key === 0x6c || key === 0x6e || key === 0x6b)) { raw(out); return; }
    out.push(...addr(cursor));
    let any = false;
    for (let f = 0; f < size(); f++) {
      if (cells[f].fa < 0) continue;
      any = true;
      if (!(cells[f].fa & 1)) continue;
      out.push(0x11, ...addr(wrap(f + 1)));
      for (let p = wrap(f + 1); cells[p].fa < 0; p = wrap(p + 1)) out.push(...encode(cells[p]));
    }
    if (!any) for (const c of cells) out.push(...encode(c));
    raw(out);
  }

  function readBuffer() {
    const out = [aid, ...addr(cursor)];
    for (const c of cells) {
      if (c.fa >= 0) out.push(0x1d, CODES[c.fa & 0x3f]);
      else if (c.c === "") out.push(0);
      else out.push(...encode(c));
    }
    raw(out);
  }

  function press(key) {
    if (locked) return;
    aid = key;
    if (key === 0x6d) { rows = 24; wipe(); }
    locked = true;
    readModified(key, false);
    draw();
  }

  // --- the keyboard ---
  function refuse(text) { note = text; draw(); }

  function type(ch) {
    if (locked) return false;
    const f = fieldOf(cursor);
    if (cells[cursor].fa >= 0 || guarded(f)) { refuse("protected"); return false; }
    if (numeric(f) && !/[0-9.\-]/.test(ch)) { refuse("numeric field"); return false; }
    const ge = !toCP.has(ch) && toGE.has(ch);
    if (!ge && !toCP.has(ch)) return false;
    if (insert) {
      let e = cursor;
      while (cells[e].fa < 0 && cells[e].c !== "" && wrap(e + 1) !== cursor) e = wrap(e + 1);
      if (cells[e].fa >= 0) { // take a blank from the end of the field
        let p = wrap(e - 1);
        if (cells[p].c !== " " || p === cursor) { refuse("field full"); return false; }
        e = p;
      }
      for (let p = e; p !== cursor; p = wrap(p - 1)) Object.assign(cells[p], { c: cells[wrap(p - 1)].c, ge: cells[wrap(p - 1)].ge });
    }
    // Empty positions before the text become blanks, as the user sees them.
    Object.assign(cells[cursor], { c: ch, ge: ge });
    if (f >= 0) cells[f].fa |= 1;
    cursor = wrap(cursor + 1);
    if (cells[cursor].fa >= 0) {
      const skip = (cells[cursor].fa & 0x30) === 0x30;
      cursor = skip ? nextField(cursor) : wrap(cursor + 1);
    }
    note = "";
    return true;
  }

  function erase(p) { // delete the character at p and close the gap
    const f = fieldOf(p);
    if (locked || cells[p].fa >= 0 || guarded(f)) return;
    if (f >= 0) cells[f].fa |= 1;
    let q = p;
    for (; cells[wrap(q + 1)].fa < 0 && Math.floor(wrap(q + 1) / COLS) >= Math.floor(p / COLS) && wrap(q + 1) !== p; q = wrap(q + 1)) {
      Object.assign(cells[q], { c: cells[wrap(q + 1)].c, ge: cells[wrap(q + 1)].ge });
    }
    cells[q].c = "";
  }

  function nextField(a) {
    for (let i = 0; i < size(); i++) {
      const p = wrap(a + i);
      if (cells[p].fa >= 0 && !guarded(p) && cells[wrap(p + 1)].fa < 0) return wrap(p + 1);
    }
    return cursor;
  }
  function lastField(a) {
    for (let i = 2; i < size() + 2; i++) {
      const p = wrap(a - i);
      if (cells[p].fa >= 0 && !guarded(p) && cells[wrap(p + 1)].fa < 0) return wrap(p + 1);
    }
    return cursor;
  }

  const PF = [0xf1, 0xf2, 0xf3, 0xf4, 0xf5, 0xf6, 0xf7, 0xf8, 0xf9, 0x7a, 0x7b, 0x7c, 0xc1, 0xc2, 0xc3, 0xc4, 0xc5, 0xc6, 0xc7, 0xc8, 0xc9, 0x4a, 0x4b, 0x4c];
  const actions = {
    Enter: () => press(0x7d),
    Pause: () => press(0x6d),
    Tab: (e) => { cursor = e.shiftKey ? lastField(cursor) : nextField(cursor); },
    Home: () => { cursor = nextField(0); },
    End: (e) => {
      const f = fieldOf(cursor);
      if (e.shiftKey) {
        if (locked || guarded(f) || cells[cursor].fa >= 0) return;
        for (let p = cursor; cells[p].fa < 0; p = wrap(p + 1)) { cells[p].c = ""; if (wrap(p + 1) === cursor) break; }
        if (f >= 0) cells[f].fa |= 1;
        return;
      }
      if (f < 0 || guarded(f)) return;
      let last = wrap(f + 1);
      for (let p = last; cells[p].fa < 0; p = wrap(p + 1)) if (cells[p].c.trim() !== "") last = wrap(p + 1);
      cursor = cells[last].fa >= 0 ? wrap(last - 1) : last;
    },
    Insert: () => { insert = !insert; },
    Escape: () => { insert = false; note = ""; if (ws && ws.readyState === 1 && aid === 0x60) locked = false; },
    Delete: () => erase(cursor),
    Backspace: () => {
      const p = wrap(cursor - 1);
      if (cells[p].fa >= 0 || guarded(fieldOf(p))) return;
      cursor = p;
      erase(p);
    },
    ArrowLeft: () => { cursor = wrap(cursor - 1); },
    ArrowRight: () => { cursor = wrap(cursor + 1); },
    ArrowUp: () => { cursor = wrap(cursor - COLS); },
    ArrowDown: () => { cursor = wrap(cursor + COLS); },
    PageUp: () => press(PF[6]),
    PageDown: () => press(PF[7]),
  };

  screen.addEventListener("keydown", (e) => {
    if (e.isComposing) return;
    const fn = /^F(\d+)$/.exec(e.key);
    if (fn) { e.preventDefault(); press(PF[(+fn[1] - 1 + (e.shiftKey ? 12 : 0)) % 24]); return; }
    if (e.altKey && !e.ctrlKey && /^Digit[123]$/.test(e.code)) { e.preventDefault(); press([0x6c, 0x6e, 0x6b][+e.code[5] - 1]); return; }
    if (e.ctrlKey && e.key === "Backspace") { e.preventDefault(); press(0x6d); return; }
    if (actions[e.key] && !e.metaKey) { e.preventDefault(); actions[e.key](e); draw(); return; }
    // AltGr arrives as Ctrl+Alt on some systems.
    if (e.key.length === 1 && !e.metaKey && (!e.ctrlKey || e.altKey)) { e.preventDefault(); type(e.key); draw(); }
  });

  screen.addEventListener("paste", (e) => {
    e.preventDefault();
    const column = cursor % COLS;
    const lines = e.clipboardData.getData("text").replace(/\r/g, "").replace(/\t/g, "    ").split("\n");
    if (lines[lines.length - 1] === "") lines.pop();
    let row = Math.floor(cursor / COLS);
    lines.forEach((l, i) => {
      if (i > 0) { row++; if (row >= rows) return; cursor = row * COLS + column; }
      const end = row * COLS + COLS;
      for (const ch of l) { if (cursor >= end || Math.floor(cursor / COLS) !== row || !type(ch)) break; }
    });
    draw();
  });

  // --- the picture ---
  function draw() {
    let f = fieldOf(size() - 1);
    const text = cells.map((c) => (c.fa >= 0 || c.c === "" ? " " : c.c)).join("");
    const links = new Map();
    for (const m of text.matchAll(/https?:\/\/[^\s<>"]+/g)) links.set(m.index, m[0].replace(/[).,;:]+$/, ""));
    const out = document.createDocumentFragment();
    let link = null, until = -1;
    for (let r = 0; r < rows; r++) {
      const line = document.createElement("div");
      let run = null, key = "";
      for (let c = 0; c < COLS; c++) {
        const a = r * COLS + c, cell = cells[a];
        if (cell.fa >= 0) f = a;
        const ruler = f >= 0 ? cells[f] : blank();
        const hidden = f >= 0 && (ruler.fa & 0x0c) === 0x0c;
        let color = COLORS[cell.color || ruler.fcolor];
        if (!color) color = f < 0 ? COLORS[0xf4] : [COLORS[0xf4], COLORS[0xf2], COLORS[0xf1], COLORS[0xf7]][((ruler.fa & 0x20) >> 4) | ((ruler.fa & 0x08) >> 3)];
        const hl = cell.fa >= 0 ? 0 : cell.hl || ruler.fhl;
        if (links.has(a) && !hidden) {
          link = document.createElement("a");
          link.href = links.get(a); link.target = "_blank"; link.rel = "noopener noreferrer";
          line.appendChild(link); until = a + links.get(a).length; key = "";
        }
        if (a === until) { link = null; key = ""; }
        const k = [color, hl, a === cursor].join();
        if (k !== key) {
          run = document.createElement("span");
          if (hl === 0xf2) { run.style.background = color; run.style.color = "#000"; } else run.style.color = color;
          run.className = (hl === 0xf1 ? "b " : "") + (hl === 0xf4 ? "u " : "") + (a === cursor ? "cursor" : "");
          (link && link.parentNode === line ? link : line).appendChild(run);
          key = k;
        }
        run.textContent += hidden ? " " : text[a];
      }
      out.appendChild(line);
    }
    const chosen = String(window.getSelection && document.activeElement === screen ? window.getSelection() : "");
    if (!chosen) screen.replaceChildren(out);
    screen.classList.toggle("locked", locked);
    screen.classList.toggle("insert", insert && !locked);
    $("lock").textContent = !ws ? "not connected" : locked ? "X SYSTEM" : "ready";
    $("mode").textContent = insert ? "INSERT" : "";
    $("note").textContent = note;
    $("where").textContent = String(Math.floor(cursor / COLS) + 1).padStart(3, "0") + "/" + String((cursor % COLS) + 1).padStart(3, "0");
  }

  screen.addEventListener("mouseup", (e) => {
    if (e.target.closest("a") || String(window.getSelection())) return;
    const line = screen.children[0];
    if (!line) return;
    const box = line.getBoundingClientRect(), first = line.firstChild.getBoundingClientRect();
    const width = line.lastChild.getBoundingClientRect().right - first.left;
    const c = Math.floor((e.clientX - first.left) / (width / COLS)), r = Math.floor((e.clientY - box.top) / box.height);
    if (c >= 0 && c < COLS && r >= 0 && r < rows) { cursor = r * COLS + c; draw(); }
    screen.focus();
  });

  let audio = null;
  function bell() {
    try {
      audio = audio || new AudioContext();
      const o = audio.createOscillator(), g = audio.createGain();
      o.frequency.value = 880; g.gain.value = 0.05;
      o.connect(g).connect(audio.destination); o.start(); o.stop(audio.currentTime + 0.12);
    } catch (err) { /* no sound */ }
  }

  // --- the line ---
  function connect() {
    if (ws) { ws.close(); return; }
    alt = { 2: 24, 3: 32, 4: 43 }[$("model").value];
    rows = 24; wipe(); locked = true; note = "connecting";
    ws = new WebSocket((location.protocol === "https:" ? "wss://" : "ws://") + location.host + "/web3270/ws?model=" + $("model").value);
    ws.binaryType = "arraybuffer";
    ws.onmessage = (e) => record(new Uint8Array(e.data));
    ws.onclose = (e) => {
      ws = null; locked = true; note = e.reason || "disconnected";
      $("connect").textContent = "Connect"; $("model").disabled = false;
      draw();
    };
    $("connect").textContent = "Disconnect"; $("model").disabled = true;
    localStorage.setItem("web3270.model", $("model").value);
    screen.focus();
    draw();
  }

  function scale(by) {
    const now = parseInt(getComputedStyle(document.documentElement).getPropertyValue("--cell"), 10) + by;
    const px = Math.min(Math.max(now, 8), 40);
    document.documentElement.style.setProperty("--cell", px + "px");
    localStorage.setItem("web3270.cell", px);
  }

  document.title = conf.name + " - 3270 terminal";
  $("name").textContent = conf.name;
  $("model").value = localStorage.getItem("web3270.model") || "2";
  if (localStorage.getItem("web3270.cell")) document.documentElement.style.setProperty("--cell", localStorage.getItem("web3270.cell") + "px");
  $("connect").addEventListener("click", connect);
  $("larger").addEventListener("click", () => scale(1));
  $("smaller").addEventListener("click", () => scale(-1));
  $("help").addEventListener("click", () => $("helpbox").showModal());
  const key = (label, act) => {
    const b = document.createElement("button");
    b.type = "button"; b.textContent = label;
    b.addEventListener("click", () => { act(); screen.focus(); });
    $("keys").appendChild(b);
  };
  key("ENTER", () => press(0x7d)); key("CLEAR", () => press(0x6d));
  key("PA1", () => press(0x6c)); key("PA2", () => press(0x6e)); key("PA3", () => press(0x6b));
  key("RESET", () => { actions.Escape(); draw(); });
  PF.forEach((k, i) => key("F" + (i + 1), () => press(k)));
  wipe();
  connect();
})();
