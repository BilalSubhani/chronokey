// Search dialog keys: Up and Down move between the input and the results
// (Enter then opens the focused link, as links do). Typing while a result
// has focus goes back to the input.
document.addEventListener("keydown", (e) => {
  const dialog = document.querySelector("site-search dialog[open]");
  if (!dialog || e.altKey || e.ctrlKey || e.metaKey) return;
  const input = dialog.querySelector(".pagefind-ui__search-input");
  const links = [...dialog.querySelectorAll(".pagefind-ui__result-link")];
  const at = links.indexOf(document.activeElement);
  if (e.key === "ArrowDown" || e.key === "ArrowUp") {
    if (!links.length) return;
    e.preventDefault();
    const next = e.key === "ArrowDown" ? Math.min(at + 1, links.length - 1) : at - 1;
    const el = next < 0 ? input : links[next];
    el.focus();
    el.scrollIntoView({ block: "nearest" });
  } else if (at >= 0 && e.key.length === 1) {
    input.focus();
  }
});
