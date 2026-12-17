"use strict";

// The clock shows chrony's time, not the device's: /api/time is sampled a
// few times, and the sample with the shortest round trip, taken as arriving
// half-way through it, anchors chrony's time to performance.now(). The
// difference from Date.now() is the device's own error.

const $ = (id) => document.getElementById(id);
let anchor = null; // { server: ms, perf: ms, rtt: ms }

async function sample() {
  const t0 = performance.now();
  const res = await fetch("api/time", { cache: "no-store" });
  const body = await res.json();
  const t1 = performance.now();
  const wall = Date.now();
  const rtt = t1 - t0;
  return { server: body.time * 1000 + rtt / 2, perf: t1, wall, rtt, known: body.known };
}

async function sync() {
  let best = null;
  for (let i = 0; i < 6; i++) {
    try {
      const s = await sample();
      if (!best || s.rtt < best.rtt) best = s;
    } catch (e) { /* try the next sample */ }
  }
  if (!best) return;
  anchor = best;
  const ahead = (best.wall - best.server) / 1000;
  const within = best.rtt / 2 / 1000;
  const el = $("device");
  if (Math.abs(ahead) <= within) {
    el.textContent = `Your device's clock agrees, to within ${dur(within)}.`;
  } else {
    el.textContent = `Your device's clock is ${dur(Math.abs(ahead))} ${ahead > 0 ? "ahead" : "behind"} (± ${dur(within)}).`;
  }
}

function now() {
  return anchor.server + (performance.now() - anchor.perf);
}

const timeFmt = new Intl.DateTimeFormat(undefined, { hour: "2-digit", minute: "2-digit", second: "2-digit", hourCycle: "h23" });
const dateFmt = new Intl.DateTimeFormat(undefined, { weekday: "long", day: "numeric", month: "long", year: "numeric" });
const zoneFmt = new Intl.DateTimeFormat(undefined, { timeZoneName: "short" });
const utcFmt = new Intl.DateTimeFormat(undefined, { hour: "2-digit", minute: "2-digit", second: "2-digit", hourCycle: "h23", timeZone: "UTC" });
let shown = "";

function tick() {
  if (anchor) {
    const d = new Date(now());
    const tenth = Math.floor((d.getTime() % 1000) / 100);
    const key = `${d.getTime() - (d.getTime() % 100)}`;
    if (key !== shown) {
      shown = key;
      $("time").textContent = timeFmt.format(d);
      $("tenths").textContent = `.${tenth}`;
      const zone = zoneFmt.formatToParts(d).find((p) => p.type === "timeZoneName");
      $("date").textContent = `${dateFmt.format(d)}${zone ? " · " + zone.value : ""}`;
      $("utc").textContent = `${utcFmt.format(d)} UTC`;
    }
  }
  requestAnimationFrame(tick);
}

// Formatting.

function dur(s) {
  const a = Math.abs(s);
  if (a < 1e-3) return `${(s * 1e6).toFixed(0)} µs`;
  if (a < 1) return `${(s * 1e3).toFixed(a < 0.01 ? 2 : 1)} ms`;
  return `${s.toFixed(3)} s`;
}

function signed(s) {
  return (s > 0 ? "+" : s < 0 ? "−" : "") + dur(Math.abs(s));
}

function ago(sec) {
  if (sec < 0 || sec >= 4294967295) return "never";
  if (sec < 90) return `${Math.round(sec)} s ago`;
  if (sec < 5400) return `${Math.round(sec / 60)} min ago`;
  if (sec < 172800) return `${Math.round(sec / 3600)} h ago`;
  return `${Math.round(sec / 86400)} d ago`;
}

function period(sec) {
  if (sec < 120) return `${Math.round(sec)} s`;
  if (sec < 7200) return `${Math.round(sec / 60)} min`;
  return `${Math.round(sec / 3600)} h`;
}

function el(tag, attrs = {}, ...children) {
  const e = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs)) {
    if (k === "class") e.className = v;
    else e.setAttribute(k, v);
  }
  for (const c of children) e.append(c);
  return e;
}

// Status.

const states = {
  synchronised: ["ok", "Synchronised"],
  local: ["warn", "Isolated: serving the local clock"],
  unsynchronised: ["bad", "Not synchronised"],
};

const sourceStates = {
  "*": ["ok", "selected"],
  "+": ["ok", "combined"],
  "-": ["", "not combined"],
  // chrony marks "?" any source it can't use yet; it's unreachable only if
  // none of its last eight polls were answered (render, below).
  "?": ["warn", "unusable"],
  x: ["bad", "falseticker"],
  "~": ["warn", "too variable"],
};

function setState(cls, text) {
  $("state").className = `pill ${cls}`;
  $("state-text").textContent = text;
}

function render(s) {
  const t = s.tracking;
  const [cls, text] = states[s.state] || ["", s.state];
  setState(cls, text);

  if (s.state === "local") {
    $("ref").textContent = "Local clock";
    $("ref-sub").textContent = `stratum ${t.stratum}, no upstream reachable`;
  } else {
    $("ref").textContent = t.refName || "–";
    $("ref-sub").textContent = `stratum ${t.stratum}`;
  }
  // A positive correction means the system clock is behind.
  $("correction").textContent = t.correction === 0 ? "exact" : `${dur(Math.abs(t.correction))} ${t.correction > 0 ? "slow" : "fast"}`;
  $("last-offset").textContent = signed(t.lastOffset);
  $("rms").textContent = `RMS ${dur(t.rmsOffset)}`;
  $("root-delay").textContent = dur(t.rootDelay);
  $("root-dispersion").textContent = dur(t.rootDispersion);
  // chrony reports how slow the clock runs: positive is slow.
  $("frequency").textContent = `${Math.abs(t.frequency).toFixed(3)} ppm ${t.frequency >= 0 ? "slow" : "fast"}`;
  $("skew").textContent = `skew ${t.skew.toFixed(3)} ppm`;
  $("ref-time").textContent = t.refTime > 0 ? ago(s.time - t.refTime) : "never";
  $("interval").textContent = t.updateInterval > 0 ? `every ${period(t.updateInterval)}` : "";
  $("leap").textContent = t.leap;

  const rows = s.sources.map((src) => {
    const [scls, stext] = src.state === "?" && src.reach === 0 ? ["bad", "unreachable"] : sourceStates[src.state] || ["", src.state];
    // Why chronyd doesn't use it, when it doesn't.
    const state = el("td", {}, el("span", { class: `tag ${scls}`, title: src.why || "" }, stext));
    if (src.why && (src.health !== "ok" || src.state === "?")) {
      const why = src.why.startsWith(`${stext}: `) ? src.why.slice(stext.length + 2) : src.why;
      state.append(el("span", { class: `why ${src.health || ""}` }, why));
    }
    const name = el("td", {}, src.name);
    if (src.nts) name.append(" ", el("span", { class: "tag nts", title: `NTS, ${src.cookies} cookies` }, "NTS"));
    if (src.name !== src.address) name.append(el("span", { class: "addr" }, src.address));
    const reach = el("span", { class: "reach", title: `reach ${src.reach.toString(8).padStart(3, "0")}` });
    for (let i = 7; i >= 0; i--) reach.append(el("i", { class: (src.reach >> i) & 1 ? "on" : "" }));
    return el("tr", {},
      name,
      state,
      el("td", { class: "num" }, String(src.stratum)),
      el("td", { class: "num" }, period(2 ** src.poll)),
      el("td", {}, reach),
      el("td", { class: "num" }, src.lastRx >= 4294967295 ? "never" : ago(src.lastRx)),
      el("td", { class: "num" }, `${signed(src.offset)} ± ${dur(src.error)}`),
    );
  });
  if (!rows.length) rows.push(el("tr", {}, el("td", { class: "empty", colspan: "7" }, "No sources configured.")));
  $("sources").replaceChildren(...rows);
  const reachable = s.sources.filter((x) => x.reach !== 0).length;
  const notes = [`${reachable} of ${s.sources.length} reachable`];
  if (s.unresolved) notes.push(`${s.unresolved} more with no address yet (DNS)`);
  if (s.cantSynchronise) notes.push(`chronyd can't synchronise: ${s.cantSynchronise}`);
  $("sources-note").textContent = notes.join(" · ");

  const clients = s.clients
    .slice()
    .sort((a, b) => a.lastNtp - b.lastNtp)
    .map((c) => el("tr", {},
      el("td", { class: "mono" }, c.address),
      el("td", { class: "num" }, c.ntpPackets.toLocaleString()),
      el("td", { class: "num" }, c.ntpDropped.toLocaleString()),
      el("td", { class: "num" }, ago(c.lastNtp)),
    ));
  if (!clients.length) clients.push(el("tr", {}, el("td", { class: "empty", colspan: "4" }, "No clients yet.")));
  $("clients").replaceChildren(...clients);
  const srv = s.server;
  $("serving-note").textContent = `${srv.ntpReceived.toLocaleString()} requests, ${srv.ntpDropped.toLocaleString()} dropped, ${s.clients.length} ${s.clients.length === 1 ? "client" : "clients"}`;
  $("nts-ke").textContent = srv.ntsKeAccepted.toLocaleString();
  $("nts-ke-note").textContent = srv.ntsKeDropped ? `${srv.ntsKeDropped.toLocaleString()} dropped` : "key exchanges";
  $("nts-auth").textContent = srv.authenticated.toLocaleString();
  $("nts-share").textContent = srv.ntpReceived ? `${Math.round((100 * srv.authenticated) / srv.ntpReceived)}% of requests` : "requests";
  const upstream = s.sources.filter((x) => x.nts);
  $("nts-upstream").textContent = `${upstream.filter((x) => x.cookies > 0).length} of ${upstream.length}`;
  $("nts-upstream-note").textContent = upstream.length ? "NTS sources with cookies" : "no NTS sources configured";

  $("version").textContent = s.version;
}

async function refresh() {
  try {
    const res = await fetch("api/status", { cache: "no-store" });
    const body = await res.json();
    if (!res.ok) throw new Error(body.error || res.statusText);
    render(body);
  } catch (e) {
    setState("bad", "Can't reach chronyd");
  }
}

$("host").textContent = location.hostname || "Time";
document.title = `Time · ${location.hostname}`;
requestAnimationFrame(tick);
sync();
refresh();
setInterval(sync, 60000);
setInterval(refresh, 5000);
document.addEventListener("visibilitychange", () => {
  if (!document.hidden) { sync(); refresh(); }
});
