(function () {
  var key = "unified2api.ui.theme";
  var mode = "auto";
  try {
    var saved = localStorage.getItem(key);
    if (saved === "light" || saved === "dark" || saved === "auto") mode = saved;
  } catch (e) {}
  var dark =
    mode === "dark" ||
    (mode === "auto" &&
      typeof window.matchMedia === "function" &&
      window.matchMedia("(prefers-color-scheme: dark)").matches);
  document.documentElement.setAttribute("data-theme", dark ? "dark" : "light");
  document.documentElement.setAttribute("data-theme-mode", mode);
})();
