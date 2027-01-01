// Sets the theme before the first paint and on the sign-in page. It is a file
// because the page's content security policy blocks inline scripts.
document.documentElement.classList.toggle(
  "dark",
  localStorage.getItem("ai-funnel-theme")
    ? localStorage.getItem("ai-funnel-theme") === "dark"
    : window.matchMedia("(prefers-color-scheme: dark)").matches,
);
