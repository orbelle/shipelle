(function () {
  "use strict";
  var key = "shipelle-theme";
  var root = document.documentElement;
  var media = window.matchMedia ? window.matchMedia("(prefers-color-scheme: dark)") : null;

  function valid(v) {
    return v === "light" || v === "dark" || v === "system" ? v : "system";
  }

  function stored() {
    try {
      return valid(window.localStorage.getItem(key));
    } catch (e) {
      return "system";
    }
  }

  var current = stored();

  function resolve(choice) {
    if (choice === "light" || choice === "dark") return choice;
    return media && media.matches ? "dark" : "light";
  }

  function control() {
    return document.querySelector("select[data-testid=theme-select]");
  }

  function apply() {
    root.setAttribute("data-theme", resolve(current));
    var select = control();
    if (select) select.value = current;
  }

  function choose(choice) {
    current = valid(choice);
    try {
      window.localStorage.setItem(key, current);
    } catch (e) {}
    apply();
  }

  apply();

  if (media) {
    var follow = function () { if (current === "system") apply(); };
    if (media.addEventListener) media.addEventListener("change", follow); else if (media.addListener) media.addListener(follow);
  }

  window.addEventListener("storage", function (ev) {
    if (ev.key !== null && ev.key !== key) return;
    current = stored();
    apply();
  });

  document.addEventListener("DOMContentLoaded", function () {
    var select = control();
    if (!select) return;
    select.value = current;
    select.addEventListener("change", function () { choose(select.value); });
  });
})();
