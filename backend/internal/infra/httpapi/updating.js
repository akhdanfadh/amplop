(function () {
  // The theme the member picked in the app, as its themeScript reads it (web/src/lib/theme.ts).
  var systemDark = matchMedia("(prefers-color-scheme: dark)");
  function paint() {
    var theme = null;
    try {
      theme = localStorage.getItem("amplop-theme");
    } catch (error) {}
    var dark = theme === "dark" || (theme !== "light" && systemDark.matches);
    document.documentElement.classList.toggle("dark", dark);
  }
  paint();
  systemDark.addEventListener("change", paint);

  // Ask before loading the address again: a page load that meets no server,
  // e.g. between two tries of a start that fails, would end here.
  function askLater() {
    setTimeout(ask, {{seconds}} * 1000);
  }
  function ask() {
    // A question nothing answers, e.g. behind a proxy that holds it, must not
    // be the last one. The answer comes from memory, so 5 seconds is ample.
    fetch("{{ready}}", { signal: AbortSignal.timeout(5000) }).then(function (answer) {
      if (answer.ok) location.reload();
      else askLater();
    }, askLater);
  }
  askLater();
})();
