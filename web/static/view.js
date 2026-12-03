// Draws a result shared with `torus bench --ui`. The result is in the URL
// fragment (base64url of raw-deflated JSON, see internal/share), which the
// browser never sends to the server. Everything here builds DOM nodes and
// sets textContent; nothing from the link is ever parsed as HTML.
(function () {
  "use strict";
  var root = document.getElementById("view");
  var body = document.getElementById("view-body");
  if (!root || !body) return;
  var MAX = Number(root.dataset.max) || 65536;
  var MAX_JSON = 1 << 20;
  var SVG = "http://www.w3.org/2000/svg";
  var SLOT = { all_reduce: 1, all_gather: 2, reduce_scatter: 3, alltoall: 4, sendrecv: 5 };

  function fail(msg) {
    body.textContent = "";
    body.appendChild(el("p", { class: "empty" }, msg));
  }

  function el(tag, attrs, text) {
    var n = document.createElement(tag);
    for (var k in attrs || {}) n.setAttribute(k, attrs[k]);
    if (text != null) n.textContent = String(text);
    return n;
  }
  function svg(tag, attrs, text) {
    var n = document.createElementNS(SVG, tag);
    for (var k in attrs || {}) n.setAttribute(k, attrs[k]);
    if (text != null) n.textContent = String(text);
    return n;
  }

  // --- decoding -----------------------------------------------------------

  function decode(frag) {
    if (!frag || frag.length > MAX || !/^[A-Za-z0-9_-]+$/.test(frag)) {
      return Promise.reject(new Error("This link does not contain a torus result."));
    }
    if (typeof DecompressionStream === "undefined") {
      return Promise.reject(new Error("This browser cannot read result links. Try a current Chrome, Firefox or Safari."));
    }
    var b64 = frag.replace(/-/g, "+").replace(/_/g, "/");
    var bin = atob(b64 + "===".slice((b64.length + 3) % 4));
    var bytes = new Uint8Array(bin.length);
    for (var i = 0; i < bin.length; i++) bytes[i] = bin.charCodeAt(i);
    var stream = new Blob([bytes]).stream().pipeThrough(new DecompressionStream("deflate-raw"));
    var reader = stream.getReader(), chunks = [], total = 0;
    function pump() {
      return reader.read().then(function (r) {
        if (r.done) return;
        total += r.value.length;
        if (total > MAX_JSON) { reader.cancel(); throw new Error("This result is too large."); }
        chunks.push(r.value);
        return pump();
      });
    }
    return pump().then(function () {
      var all = new Uint8Array(total), off = 0;
      chunks.forEach(function (c) { all.set(c, off); off += c.length; });
      return JSON.parse(new TextDecoder().decode(all));
    });
  }

  // validate keeps only well-typed fields; anything else is dropped.
  function str(v, n) { return typeof v === "string" ? v.slice(0, n || 64) : ""; }
  function num(v) { return typeof v === "number" && isFinite(v) && v >= 0 ? v : 0; }
  function int(v) { return Math.floor(num(v)); }
  function validate(d) {
    if (!d || d.v !== 1 || !Array.isArray(d.runs)) throw new Error("This link is from a newer or unknown torus version.");
    var cpu = d.cpu && typeof d.cpu === "object" ? {
      name: str(d.cpu.name), sockets: int(d.cpu.sockets), cores: int(d.cpu.cores),
      threads: int(d.cpu.threads), numa: int(d.cpu.numaNodes)
    } : null;
    var runs = d.runs.slice(0, 32).map(function (r) {
      return {
        op: str(r && r.op, 32), scope: str(r && r.scope, 16), ranks: int(r && r.ranks),
        rows: (Array.isArray(r && r.rows) ? r.rows : []).slice(0, 64).filter(Array.isArray).map(function (x) {
          return { size: int(x[0]), us: num(x[1]), alg: num(x[2]), bus: num(x[3]) };
        }).filter(function (x) { return x.size > 0; })
      };
    }).filter(function (r) { return r.op && r.rows.length; });
    var at = new Date(str(d.finishedAt, 40));
    return {
      sku: str(d.sku) || "Unknown GPU", product: str(d.product), gpn: int(d.gpusPerNode) || 1,
      nodes: int(d.nodes) || 1, cpu: cpu, mem: num(d.memoryBytes),
      driver: str(d.driver), cuda: str(d.cuda), nccl: str(d.nccl), tests: str(d.ncclTests),
      at: isNaN(at) ? null : at, runs: runs
    };
  }

  // --- formatting (matches internal/server/public) -------------------------

  function humanBytes(n) {
    if (n < 1024) return n + " B";
    var exp = 0, div = 1024;
    for (var m = Math.floor(n / 1024); m >= 1024; m = Math.floor(m / 1024)) { div *= 1024; exp++; }
    var v = n / div;
    return (v === Math.trunc(v) ? v.toFixed(0) : v.toFixed(1)) + " " + "KMGTPE"[exp] + "iB";
  }
  function shortBytes(n) { return humanBytes(n).replace(".0 ", " "); }
  function memSize(n) {
    var gib = n / (1 << 30);
    return gib >= 1000 ? (gib / 1024).toFixed(1) + " TiB" : gib.toFixed(0) + " GiB";
  }
  function gbps(v) { return v > 0 ? v.toFixed(1) : "–"; }
  function readout(v) { return v >= 100 ? v.toFixed(0) : String(Number(v.toPrecision(3))); }
  function compact(v) {
    if (v >= 1e6) return v / 1e6 + "M";
    if (v >= 1e3) return v / 1e3 + "k";
    return String(Number(v.toPrecision(6)));
  }
  function slot(op) { return SLOT[op] || 0; }

  // --- page ---------------------------------------------------------------

  function render(r) {
    body.textContent = "";
    document.title = r.sku + " · shared result · torus";
    var h1 = el("h1", {}, r.sku + " ");
    h1.appendChild(el("span", { class: "dim" }, r.gpn + " GPU" + (r.gpn === 1 ? "" : "s") + " × " + r.nodes + " node" + (r.nodes === 1 ? "" : "s")));
    body.appendChild(h1);

    var facts = el("dl", { class: "facts" });
    function fact(label, main, meta, withheld) {
      var d = el("div"), dd = el("dd");
      d.appendChild(el("dt", {}, label));
      if (withheld) dd.appendChild(el("span", { class: "withheld" }, "Hidden by submitter"));
      else { dd.appendChild(document.createTextNode(main)); if (meta) dd.appendChild(el("span", { class: "meta" }, meta)); }
      d.appendChild(dd);
      facts.appendChild(d);
    }
    fact("GPU", r.product || r.sku, r.gpn + " per node × " + r.nodes + " node" + (r.nodes === 1 ? "" : "s"));
    if (r.cpu) {
      var m = [];
      if (r.cpu.sockets) m.push(r.cpu.sockets + " socket" + (r.cpu.sockets === 1 ? "" : "s"));
      if (r.cpu.cores) m.push(r.cpu.cores + " cores");
      if (r.cpu.threads) m.push(r.cpu.threads + " threads");
      if (r.cpu.numa) m.push(r.cpu.numa + " NUMA node" + (r.cpu.numa === 1 ? "" : "s"));
      fact("CPU", r.cpu.name || "Unidentified CPU", m.join(" · "));
    } else fact("CPU", "", "", true);
    if (r.mem > 0) fact("Memory", memSize(r.mem), "usable, per node"); else fact("Memory", "", "", true);
    body.appendChild(facts);

    // Peak table, all runs.
    body.appendChild(el("h2", { class: "label" }, "Peak bus bandwidth by collective"));
    var wrap = el("div", { class: "table-wrap" }), t = el("table"), thead = el("thead"), hr = el("tr");
    [["Op", ""], ["Scope", ""], ["Ranks", "num"], ["Peak busbw GB/s", "num"], ["algbw GB/s", "num"], ["At size", "num"]].forEach(function (c) {
      hr.appendChild(el("th", c[1] ? { scope: "col", class: c[1] } : { scope: "col" }, c[0]));
    });
    thead.appendChild(hr); t.appendChild(thead);
    var tb = el("tbody");
    r.runs.forEach(function (run) {
      var pk = { bus: 0, alg: 0, size: 0 };
      run.rows.forEach(function (x) { if (x.bus > pk.bus) pk = { bus: x.bus, alg: x.alg, size: x.size }; });
      var tr = el("tr");
      tr.appendChild(el("td", { class: "mono" }, run.op));
      tr.appendChild(el("td", {}, run.scope || "host"));
      tr.appendChild(el("td", { class: "num mono" }, run.ranks));
      tr.appendChild(el("td", { class: "num mono" }, gbps(pk.bus)));
      tr.appendChild(el("td", { class: "num mono" }, gbps(pk.alg)));
      tr.appendChild(el("td", { class: "num mono" }, pk.size ? humanBytes(pk.size) : "–"));
      tb.appendChild(tr);
    });
    t.appendChild(tb); wrap.appendChild(t); body.appendChild(wrap);

    // Charts use the runs that represent the whole result.
    var scope = r.nodes > 1 ? "fabric" : "host";
    var use = r.runs.filter(function (x) { return (x.scope || "host") === scope && x.rows.length > 1; })
      .sort(function (a, b) { return (slot(a.op) || 99) - (slot(b.op) || 99); });
    if (use.length) {
      body.appendChild(chart("busbw", "Bus bandwidth by message size", use, function (x) { return x.bus; }, false, "GB/s"));
      body.appendChild(chart("latency", "Latency by message size", use, function (x) { return x.us; }, true, "µs"));
      body.appendChild(dataTables(use));
    }

    body.appendChild(el("h2", { class: "label" }, "Environment"));
    var env = el("dl", { class: "env" });
    [["Driver", r.driver], ["CUDA", r.cuda], ["NCCL", r.nccl], ["nccl-tests", r.tests],
     ["Finished", r.at ? r.at.toISOString().slice(0, 16).replace("T", " ") + " UTC" : ""]].forEach(function (p) {
      if (!p[1]) return;
      env.appendChild(el("dt", {}, p[0]));
      env.appendChild(el("dd", { class: "mono" }, p[1]));
    });
    body.appendChild(env);
    document.dispatchEvent(new Event("torus:rendered"));
  }

  // chart mirrors internal/server/public/chart.go.
  function chart(id, title, runs, val, logY, unit) {
    var W = 720, H = 280, L = 56, R = 118, T = 14, B = 36, PW = W - L - R, PH = H - T - B;
    var minS = Infinity, maxS = 1, lo = Infinity, hi = 0;
    runs.forEach(function (run) {
      run.rows.forEach(function (x) {
        minS = Math.min(minS, x.size); maxS = Math.max(maxS, x.size);
        var v = val(x); if (v > 0) { lo = Math.min(lo, v); hi = Math.max(hi, v); }
      });
    });
    var x0 = Math.log2(minS), x1 = Math.log2(maxS);
    var X = function (s) { return L + (Math.log2(s) - x0) / Math.max(x1 - x0, 1e-9) * PW; };
    var Y, yt = [];
    if (logY) {
      var d0 = Math.floor(Math.log10(lo)), d1 = Math.ceil(Math.log10(hi)); if (d1 === d0) d1++;
      Y = function (v) { return T + PH - (Math.log10(v) - d0) / (d1 - d0) * PH; };
      for (var d = d0; d <= d1; d++) yt.push([Y(Math.pow(10, d)), compact(Math.pow(10, d))]);
    } else {
      var raw = hi / 5, mag = Math.pow(10, Math.floor(Math.log10(raw))), step = mag;
      [1, 2, 5, 10].some(function (m) { step = m * mag; return step >= raw; });
      var top = Math.ceil(hi / step) * step;
      Y = function (v) { return T + PH - v / top * PH; };
      for (var v = 0; v <= top + step / 2; v += step) yt.push([Y(v), compact(v)]);
    }

    var fig = el("figure", { class: "chart", "data-chart": "" });
    fig.appendChild(el("figcaption", { class: "label", id: id + "-t" }, title));
    var cw = el("div", { class: "chart-wrap" });
    var s = svg("svg", { viewBox: "0 0 " + W + " " + H, role: "img", "aria-labelledby": id + "-t" });
    yt.forEach(function (t) {
      s.appendChild(svg("line", { class: "grid", x1: L, x2: L + PW, y1: t[0], y2: t[0] }));
      s.appendChild(svg("text", { class: "tick", x: L - 10, y: t[0], dy: ".32em", "text-anchor": "end" }, t[1]));
    });
    s.appendChild(svg("line", { class: "axis", x1: L, x2: L + PW, y1: T + PH, y2: T + PH }));
    var e0 = Math.ceil(x0);
    for (var e = e0; e <= x1; e++) {
      if ((e - e0) % 4 === 0) s.appendChild(svg("text", { class: "tick", x: X(Math.pow(2, e)), y: T + PH + 22, "text-anchor": "middle" }, shortBytes(Math.pow(2, e))));
    }
    var tips = {}, sizes = [], ends = [];
    runs.forEach(function (run) {
      var d = "", ex = 0, ey = 0;
      run.rows.forEach(function (x) {
        var v = val(x);
        if (v < 0 || (logY && v === 0)) return;
        var px = X(x.size), py = Y(v);
        d += (d ? " L" : "M") + px.toFixed(1) + " " + py.toFixed(1);
        ex = px; ey = py;
        if (!tips[x.size]) { tips[x.size] = []; sizes.push(x.size); }
        tips[x.size].push(run.op + " " + readout(v) + " " + unit);
      });
      if (!d) return;
      var k = slot(run.op);
      s.appendChild(svg("path", { class: "line s" + k, d: d }));
      s.appendChild(svg("circle", { class: "dot s" + k, cx: ex, cy: ey, r: 3.5 }));
      ends.push({ op: run.op, x: ex + 12, y: ey });
    });
    ends.sort(function (a, b) { return a.y - b.y; });
    for (var i = 1; i < ends.length; i++) if (ends[i].y < ends[i - 1].y + 13) ends[i].y = ends[i - 1].y + 13;
    ends.forEach(function (e) { s.appendChild(svg("text", { class: "end-label", x: e.x, y: e.y, dy: ".32em" }, e.op)); });
    s.appendChild(svg("line", { class: "cross", x1: 0, x2: 0, y1: T, y2: T + PH, visibility: "hidden" }));
    sizes.sort(function (a, b) { return a - b; });
    sizes.forEach(function (sz, i) {
      var mid = X(sz), left = i ? (X(sizes[i - 1]) + mid) / 2 : L, right = i < sizes.length - 1 ? (X(sizes[i + 1]) + mid) / 2 : L + PW;
      s.appendChild(svg("rect", { class: "hit", x: left, y: T, width: right - left, height: PH, "data-mid": mid, "data-tip": [humanBytes(sz)].concat(tips[sz]).join("|") }));
    });
    cw.appendChild(s);
    var tip = el("div", { class: "tip" }); tip.hidden = true; cw.appendChild(tip);
    fig.appendChild(cw);
    if (runs.length > 1) {
      var ul = el("ul", { class: "legend" });
      runs.forEach(function (run) {
        var li = el("li");
        li.appendChild(el("span", { class: "sw s" + slot(run.op) }));
        li.appendChild(document.createTextNode(run.op));
        ul.appendChild(li);
      });
      fig.appendChild(ul);
    }
    return fig;
  }

  function dataTables(runs) {
    var det = el("details", { class: "data" });
    det.appendChild(el("summary", {}, "Data by message size"));
    [["Out-of-place bus bandwidth, GB/s", function (x) { return x.bus; }],
     ["Out-of-place time per operation, µs", function (x) { return x.us; }]].forEach(function (spec) {
      var cells = {}, sizes = [];
      runs.forEach(function (run, i) {
        run.rows.forEach(function (x) {
          if (!cells[x.size]) { cells[x.size] = []; sizes.push(x.size); }
          cells[x.size][i] = readout(spec[1](x));
        });
      });
      sizes.sort(function (a, b) { return a - b; });
      var w = el("div", { class: "table-wrap" }), t = el("table");
      t.appendChild(el("caption", {}, spec[0]));
      var hr = el("tr");
      hr.appendChild(el("th", { scope: "col" }, "Size"));
      runs.forEach(function (run) { hr.appendChild(el("th", { scope: "col", class: "num mono" }, run.op)); });
      var th = el("thead"); th.appendChild(hr); t.appendChild(th);
      var tb = el("tbody");
      sizes.forEach(function (sz) {
        var tr = el("tr");
        tr.appendChild(el("th", { scope: "row", class: "mono" }, humanBytes(sz)));
        runs.forEach(function (_, i) { tr.appendChild(el("td", { class: "num mono" }, cells[sz][i] || "")); });
        tb.appendChild(tr);
      });
      t.appendChild(tb); w.appendChild(t); det.appendChild(w);
    });
    return det;
  }

  function load() {
    decode(location.hash.slice(1)).then(validate).then(render).catch(function (e) {
      fail(e instanceof SyntaxError || !e.message ? "This link is damaged or incomplete." : e.message);
    });
  }
  window.addEventListener("hashchange", load);
  load();
})();
