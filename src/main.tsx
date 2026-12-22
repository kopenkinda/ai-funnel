import React from "react";
import { createRoot } from "react-dom/client";
import { BrowserRouter } from "react-router";
import "./styles.css";
import { App } from "./App.tsx";

if (
  window.location.pathname.startsWith("/widget/") &&
  "serviceWorker" in navigator
) {
  window.addEventListener("load", () => {
    void navigator.serviceWorker
      .register("/widget/sw.js", { scope: "/widget/" })
      .catch(() => {
        // Widgets still work online when service workers are unavailable.
      });
  });
}

createRoot(document.getElementById("root")!).render(
  <React.StrictMode>
    <BrowserRouter>
      <App />
    </BrowserRouter>
  </React.StrictMode>,
);
