import { afterEach, describe, expect, it } from "vitest";
import { cleanup, render, screen } from "@testing-library/react";
import { ArtifactPreviewModal } from "./artifact-preview-modal";
import {
  resetActiveHostConnectionForTest,
  setActiveHostConnection,
} from "@/lib/host-connection";
import type { PlanArtifact } from "@/lib/plan-artifacts";

afterEach(() => {
  cleanup();
  resetActiveHostConnectionForTest();
});

describe("ArtifactPreviewModal", () => {
  const sameOriginArtifact: PlanArtifact = {
    label: "eval.html",
    displayPath: "/api/plans/shl-175/artifacts/eval.html",
    previewUrl: "/api/plans/shl-175/artifacts/eval.html",
    sameOrigin: true,
  };

  it("keeps relative preview/evaluation paths in viewer mode", () => {
    render(<ArtifactPreviewModal artifact={sameOriginArtifact} onClose={() => {}} />);
    const iframe = screen.getByTitle("Preview eval.html");
    const link = screen.getByRole("link", { name: /open in new tab/i });
    expect(iframe.getAttribute("src")).toBe("/api/plans/shl-175/artifacts/eval.html");
    expect(link.getAttribute("href")).toBe("/api/plans/shl-175/artifacts/eval.html");
  });

  it("resolves host-relative preview and evaluation paths against the bound host in bundled mode", () => {
    setActiveHostConnection({
      hostId: "hA",
      name: "host-a",
      origin: "http://127.0.0.1:21001",
      wsOrigin: "ws://127.0.0.1:21001",
      mode: "bundled",
      negotiatedApiVersion: 1,
      health: { status: "ok" },
      status: "connected",
      error: null,
      errorCode: null,
    });

    render(<ArtifactPreviewModal artifact={sameOriginArtifact} onClose={() => {}} />);
    const iframe = screen.getByTitle("Preview eval.html");
    const link = screen.getByRole("link", { name: /open in new tab/i });
    expect(iframe.getAttribute("src")).toBe(
      "http://127.0.0.1:21001/api/plans/shl-175/artifacts/eval.html",
    );
    expect(link.getAttribute("href")).toBe(
      "http://127.0.0.1:21001/api/plans/shl-175/artifacts/eval.html",
    );
  });

  it("blocks protocol-relative sameOrigin paths fail-closed", () => {
    render(
      <ArtifactPreviewModal
        artifact={{ ...sameOriginArtifact, previewUrl: "//evil.example/a.html" }}
        onClose={() => {}}
      />,
    );
    expect(screen.getByText(/blocked unsafe artifact url/i)).toBeInTheDocument();
  });
});
