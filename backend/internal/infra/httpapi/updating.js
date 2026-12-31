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

  // amplop's problem types, which tell its own answers from a proxy's.
  var updating = "{{updating}}";
  var stopping = "{{stopping}}";
  var notFound = "{{notFound}}";

  // What the page says once the wait takes long, and once amplop itself has
  // said nothing for as long, each a whole message: the web app's words and
  // time (web/src/components/updating-page.tsx, web/src/api/updating.ts).
  var longAfter = 5 * 60 * 1000;
  var long = {
    title: "amplop is taking longer than usual",
    text: "It's still starting or updating. Ask your administrator to check amplop's log. Keep this tab open, and amplop loads once it's ready.",
  };
  var silent = {
    title: "amplop isn't answering",
    text: "Ask your administrator to check amplop's log. Keep this tab open, and amplop loads once it's ready.",
  };
  var openedAt = Date.now();
  // When amplop last said that it is not ready, first by sending this page.
  var heardAt = openedAt;
  var said = null;
  function say(words) {
    // Written once: a screen reader reads out each change.
    if (words === said) return;
    said = words;
    document.title = words.title;
    document.querySelector("h1").textContent = words.title;
    document.querySelector("main p").textContent = words.text;
  }

  // Ask before loading the address again: a page load that meets no server,
  // e.g. between two tries of a start that fails, would end here.
  function askLater() {
    setTimeout(ask, {{seconds}} * 1000);
  }
  function ask() {
    // A question nothing answers, e.g. behind a proxy that holds it, must not
    // be the last one. The answer comes from memory, so 5 seconds is ample.
    fetch("{{ready}}", { signal: AbortSignal.timeout(5000) })
      .then(function (answer) {
        // A proxy's own page is no JSON, so reading it fails: no answer.
        return answer.ok || answer.json();
      })
      .then(hear, function () {
        hear(null);
      });
  }
  // hear takes true for a copy that is ready, a problem, or null for no
  // answer of amplop's.
  function hear(answer) {
    var type = answer && answer.type;
    // A release from before the ready check answers 404, and serves.
    if (answer === true || type === notFound) {
      location.reload();
      return;
    }
    // Offline, the wait is the reader's own connection, which no administrator
    // can mend: the words stay, and the silence does not count.
    var online = navigator.onLine;
    if (!online || type === updating || type === stopping) heardAt = Date.now();
    if (online && Date.now() - heardAt >= longAfter) say(silent);
    else if (online && Date.now() - openedAt >= longAfter) say(long);
    askLater();
  }
  askLater();
})();
