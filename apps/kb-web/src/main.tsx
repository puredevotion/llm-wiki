import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { App } from "./App";
import { AppProvider } from "./lib/app";
import { startPwa } from "./lib/pwa";
import { UIProvider } from "./ui/Provider";
import "./ui/global.css";

// Before the first render: the browser fires beforeinstallprompt once and early.
startPwa();

const root = document.getElementById("root");
if (root === null) throw new Error("#root element missing from index.html");

createRoot(root).render(
  <StrictMode>
    <UIProvider>
      <AppProvider>
        <App />
      </AppProvider>
    </UIProvider>
  </StrictMode>,
);
