// The account page's refresh of "Your nodes": every 15 seconds while the tab is in view it asks the
// gateway what the signed-in account's own nodes do now (GET /account/nodes/live) and rewrites each row's
// status, work and speed, and the summary line. It reads nothing else on the page and sends nothing but
// that GET. It writes text only (textContent, never HTML); a link is made only for a path on this site.
// Hidden, it stops; after an error it waits twice as long each time, up to five minutes; signed out, it
// stops for good. Without it the page is as it was loaded.
//
// SPDX-License-Identifier: Apache-2.0
(function () {
  "use strict";
  var EVERY = 15000, LONGEST = 300000, PATH = "/account/nodes/live";
  var table = document.querySelector("table.nodes");
  var state = document.querySelector("[data-live-state]");
  if (!table || !state || !window.fetch || !window.AbortController) return;

  var wait = EVERY, timer = 0, last = Date.now(), shown = "", busy = false, stopped = false, seen = {};

  function el(tag, cls, text) {
    var e = document.createElement(tag);
    if (cls) e.className = cls;
    e.textContent = text;
    return e;
  }

  // sitePath: href is a path on this site and nothing else. No control character (a browser drops tabs
  // and newlines from a URL, so "/<tab>/host" would be "//host") and no backslash; it starts with one
  // slash; and resolved as the browser will resolve it, it stays on this origin.
  function sitePath(href) {
    if (!/^\/[^\/]/.test(href) || /[\u0000-\u001f\u007f-\u009f\\]/.test(href)) return false;
    try {
      return new URL(href, location.href).origin === location.origin;
    } catch (e) {
      return false;
    }
  }

  function statusCell(td, n) {
    var badge = /^[a-z]+$/.test(n.badge || "") ? " " + n.badge : "";
    td.textContent = "";
    td.appendChild(el("span", "badge" + badge, String(n.status || "")));
    if (n.note) td.appendChild(el("span", "sub", String(n.note)));
  }

  function workCell(td, n) {
    td.textContent = "";
    if (!n.connected) { td.textContent = "\u2014"; return; }
    var science = Array.isArray(n.science) ? n.science : [], any = false;
    science.forEach(function (w) {
      if (any) td.appendChild(document.createTextNode("; "));
      any = true;
      var href = String(w.href || "");
      if (sitePath(href)) {
        var a = el("a", "", String(w.text || ""));
        a.setAttribute("href", href);
        td.appendChild(a);
      } else {
        td.appendChild(document.createTextNode(String(w.text || "")));
      }
      if (w.detail) {
        td.appendChild(document.createTextNode(" "));
        td.appendChild(el("span", "mut", "(" + w.detail + ")"));
      }
    });
    if (n.people) td.appendChild(document.createTextNode((any ? "; " : "") + n.people));
    if (!any && !n.people) td.textContent = "Nothing";
  }

  function show(v) {
    var rows = {}, changed = false, nodes = Array.isArray(v.nodes) ? v.nodes : [];
    table.querySelectorAll("tr[data-live-row]").forEach(function (tr) { rows[tr.getAttribute("data-live-row")] = tr; });
    nodes.forEach(function (n) {
      var tr = rows[n.key], sig = JSON.stringify(n);
      delete rows[n.key];
      if (!tr) { changed = true; return; }
      if (seen[n.key] === sig) return;
      seen[n.key] = sig;
      var s = tr.querySelector("[data-live-status]"), w = tr.querySelector("[data-live-work]"), sp = tr.querySelector("[data-live-speed]");
      if (s) statusCell(s, n);
      if (w) workCell(w, n);
      if (sp) sp.textContent = n.connected && n.speed ? String(n.speed) : "\u2014";
    });
    if (Object.keys(rows).length) changed = true;
    var sum = document.querySelector(".sum-nodes"), speed = document.querySelector("[data-nodes-speed]");
    if (sum && v.summary) {
      sum.textContent = String(v.summary);
      sum.setAttribute("data-nodes-working", Number(v.working) + "/" + Number(v.total));
    }
    if (speed) {
      var fig = speed.querySelector("[data-speed-sum]");
      if (fig) fig.textContent = String(v.speed || "");
      speed.hidden = !v.speed;
    }
    shown = new Date().toLocaleTimeString();
    state.textContent = "Updated " + shown + "." + (changed ? " Your list of nodes has changed: reload the page to see it." : "");
  }

  function stop(why) {
    stopped = true;
    clearTimeout(timer);
    state.textContent = why;
  }

  function failed() {
    wait = Math.min(wait * 2, LONGEST);
    state.textContent = "Could not refresh" + (shown ? " (showing " + shown + ")" : " (showing the page as loaded)") +
      "; trying again in " + Math.round(wait / 1000) + " seconds.";
  }

  function refresh() {
    if (stopped || busy || document.hidden) return;
    busy = true;
    last = Date.now();
    var abort = new AbortController(), giveUp = setTimeout(function () { abort.abort(); }, 10000);
    fetch(PATH, { credentials: "same-origin", cache: "no-store", headers: { Accept: "application/json" }, signal: abort.signal })
      .then(function (r) {
        if (r.status === 401 || r.status === 403) {
          stop("Not refreshing any more: you are signed out, or this is not available. Reload the page.");
          return null;
        }
        if (!r.ok) throw new Error("HTTP " + r.status);
        return r.json();
      })
      .then(function (v) { if (v) { show(v); wait = EVERY; } })
      .catch(failed)
      .then(function () { clearTimeout(giveUp); busy = false; plan(); });
  }

  // plan sets the next refresh: wait after the last one started, so never sooner than EVERY.
  function plan() {
    clearTimeout(timer);
    if (stopped || document.hidden) return;
    timer = setTimeout(refresh, Math.max(0, last + wait - Date.now()));
  }

  document.addEventListener("visibilitychange", plan);
  plan();
})();
