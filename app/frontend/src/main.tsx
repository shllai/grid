import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { RouterProvider } from "@tanstack/react-router";
import { router } from "./router";
import {
  bootstrapBundledHostConnection,
  isBundledUiLocation,
} from "@/lib/host-connection";
import { registerServiceWorker } from "@/lib/push";
import "./globals.css";

void bootstrapBundledHostConnection();

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <RouterProvider router={router} />
  </StrictMode>,
);

// Register the Web Push service worker on app load. Guarded + fail-silent: a
// browser without service-worker support (or an insecure / bundled context) is a no-op.
if (!isBundledUiLocation()) {
  void registerServiceWorker();
}
