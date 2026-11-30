import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import "./styles.css";
import { App } from "./app/App";
import { isSessionGoneMessage } from "./wire/sessionIds";
import { toast, errorText } from "./panels/toasts";

// A rejected promise nobody handled must not vanish silently; restart-time refusals are expected noise.
window.addEventListener("unhandledrejection", (event) => {
  event.preventDefault();
  const text = errorText(event.reason);
  if (!isSessionGoneMessage(text)) toast.error(text);
});

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <App />
  </StrictMode>,
);
