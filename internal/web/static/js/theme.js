// Loaded before the page is drawn, so that it never flashes in the
// wrong colours. data-theme is always "light" or "dark".
(() => {
  const dark = matchMedia("(prefers-color-scheme: dark)");
  window.applyTheme = () => {
    let wanted = "auto";
    try { wanted = localStorage.getItem("theme") || "auto"; } catch (e) { /* no storage */ }
    const isDark = wanted === "dark" || (wanted !== "light" && dark.matches);
    document.documentElement.dataset.theme = isDark ? "dark" : "light";
  };
  dark.addEventListener("change", window.applyTheme);
  window.applyTheme();
})();
