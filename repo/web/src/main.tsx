import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { BrowserRouter } from "react-router-dom";
import { App } from "./App";
import { CaptureProviderRoot } from "./capture/CaptureProvider";
import "./styles.css";
import "./theme/rodi-glass.css";

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <BrowserRouter>
      <CaptureProviderRoot>
        <App />
      </CaptureProviderRoot>
    </BrowserRouter>
  </StrictMode>,
);
