(function () {
  "use strict";
  var state = document.querySelector("[data-testid=live-state]");
  var at = document.querySelector("[data-testid=collected-at]");
  var form = document.querySelector("form[data-testid=refresh]");
  var button = form ? form.querySelector("button") : null;
  var targets = [];
  var rows = document.getElementById("rows");
  if (rows) targets.push({ el: rows, part: "rows" });
  var boxes = document.getElementById("sandboxes");
  if (boxes) targets.push({ el: boxes, part: "sandboxes" });
  var sources = document.getElementById("sources");
  if (sources) targets.push({ el: sources, part: "sources" });
  var st = document.getElementById("state");
  if (st) targets.push({ el: st, part: "state" });
  var busy = false, again = false, unlock = null;

  function say(text) { if (state) state.textContent = text; }

  function release() {
    if (unlock) { clearTimeout(unlock); unlock = null; }
    if (button) button.disabled = false;
  }

  function changed(c) {
    if (c.type === "checkbox" || c.type === "radio") return c.checked !== c.defaultChecked;
    if (c.tagName === "SELECT") {
      for (var i = 0; i < c.options.length; i++) if (c.options[i].selected !== c.options[i].defaultSelected) return true;
      return false;
    }
    return c.value !== c.defaultValue;
  }

  function held(el) {
    var out = [];
    var list = el.querySelectorAll("input, select, textarea");
    for (var i = 0; i < list.length; i++) {
      var c = list[i];
      if (c.type === "hidden" || !c.name) continue;
      var focused = c === document.activeElement;
      if (!focused && !changed(c)) continue;
      out.push({ action: c.form ? c.form.getAttribute("action") : "", name: c.name, value: c.value, checked: c.checked, focused: focused });
    }
    return out;
  }

  function restore(el, saved) {
    saved.forEach(function (s) {
      var forms = el.querySelectorAll("form");
      for (var i = 0; i < forms.length; i++) {
        if ((forms[i].getAttribute("action") || "") !== s.action) continue;
        var c = forms[i].elements.namedItem(s.name);
        if (!c || c.type === "hidden") continue;
        if (c.type === "checkbox" || c.type === "radio") c.checked = s.checked; else c.value = s.value;
        if (s.focused) c.focus();
      }
    });
  }

  function partURL(part) {
    var u = new URL(window.location.href);
    u.searchParams.set("part", part);
    u.searchParams.delete("done");
    return u.pathname + u.search;
  }

  function reload() {
    if (busy) { again = true; return; }
    busy = true;
    Promise.all(targets.map(function (t) {
      return fetch(partURL(t.part), { credentials: "same-origin", headers: { "Accept": "text/html" } }).then(function (r) {
        if (!r.ok) throw new Error("status " + r.status);
        var c = r.headers.get("X-Collected");
        return r.text().then(function (html) {
          var saved = held(t.el);
          t.el.innerHTML = html;
          restore(t.el, saved);
          if (c && at) at.textContent = c;
        });
      });
    })).then(function () {
      document.body.setAttribute("data-version", String(lastVersion));
      say("live");
    }, function (e) {
      say("update failed: " + e.message);
    }).then(function () {
      busy = false;
      if (again) { again = false; reload(); }
    });
  }

  var lastVersion = Number(document.body.getAttribute("data-version"));
  if (window.EventSource && targets.length) {
    var es = new EventSource("/events?since=" + lastVersion);
    es.addEventListener("open", function () { say("live"); });
    es.addEventListener("error", function () { say("reconnecting"); });
    es.addEventListener("change", function (ev) {
      lastVersion = Number(ev.lastEventId);
      release();
      reload();
    });
    es.addEventListener("collected", function (ev) {
      try {
        var b = JSON.parse(ev.data);
        if (b.collected && at) at.textContent = b.collected;
      } catch (e) {}
      release();
      say("live");
    });
  }

  if (form && button && window.fetch) {
    form.addEventListener("submit", function (ev) {
      ev.preventDefault();
      if (button.disabled) return;
      button.disabled = true;
      say("collecting");
      unlock = setTimeout(release, 3000);
      fetch("/refresh", {
        method: "POST",
        credentials: "same-origin",
        headers: { "Accept": "application/json" },
        body: new URLSearchParams(new FormData(form))
      }).then(function (r) {
        if (!r.ok) return r.json().then(function (b) { throw new Error(b.error || ("status " + r.status)); });
        return r.json();
      }).then(function (b) {
        say(b.started ? "collect " + b.collect_id + " started" : "joined collect " + b.collect_id);
      }, function (e) {
        say("refresh failed: " + e.message);
        release();
      });
    });
  }

  ["load", "logs"].forEach(function (id) {
    var box = document.getElementById(id);
    if (!box || !box.getAttribute("data-src") || !window.fetch) return;
    fetch(box.getAttribute("data-src"), { credentials: "same-origin" }).then(function (r) {
      if (!r.ok || r.redirected) throw new Error("status " + r.status);
      return r.text();
    }).then(function (html) {
      box.innerHTML = html;
    }).catch(function () {
      var missing = box.getAttribute("data-missing");
      if (missing) box.textContent = missing;
    });
  });
})();
