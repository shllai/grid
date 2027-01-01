import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
  ComposeAttachmentPreviewModal,
  MAX_TEXT_PREVIEW_BYTES,
  classifyAttachmentKind,
  formatFileSize,
} from "./compose-attachment-preview-modal";

const copyToClipboardMock = vi.hoisted(() => vi.fn().mockResolvedValue(undefined));

vi.mock("@/lib/clipboard", () => ({
  copyToClipboard: copyToClipboardMock,
}));

describe("ComposeAttachmentPreviewModal", () => {
  let createObjectUrlSpy: ReturnType<typeof vi.spyOn>;
  let revokeObjectUrlSpy: ReturnType<typeof vi.spyOn>;

  beforeEach(() => {
    copyToClipboardMock.mockClear();
    let seq = 0;
    createObjectUrlSpy = vi
      .spyOn(URL, "createObjectURL")
      .mockImplementation(() => `blob:test-preview-${++seq}`);
    revokeObjectUrlSpy = vi.spyOn(URL, "revokeObjectURL").mockImplementation(() => {});
  });

  afterEach(() => {
    cleanup();
    createObjectUrlSpy.mockRestore();
    revokeObjectUrlSpy.mockRestore();
  });

  it("classifies known MIME types, extension fallbacks, and unknown binaries", () => {
    expect(classifyAttachmentKind(new File([""], "photo.png", { type: "image/png" }))).toBe("image");
    expect(classifyAttachmentKind(new File([""], "notes.md", { type: "text/markdown" }))).toBe("markdown");
    expect(classifyAttachmentKind(new File([""], "README.md", { type: "" }))).toBe("markdown");
    expect(classifyAttachmentKind(new File([""], "config.yaml", { type: "" }))).toBe("text");
    expect(classifyAttachmentKind(new File([""], "data.json", { type: "application/json" }))).toBe("text");
    expect(classifyAttachmentKind(new File([""], "table.csv", { type: "text/csv" }))).toBe("text");
    expect(classifyAttachmentKind(new File([""], "app.log", { type: "" }))).toBe("text");
    expect(classifyAttachmentKind(new File([""], "main.go", { type: "" }))).toBe("text");
    expect(classifyAttachmentKind(new File([""], "spec.pdf", { type: "application/pdf" }))).toBe("pdf");
    expect(classifyAttachmentKind(new File([""], "clip.mp3", { type: "audio/mpeg" }))).toBe("audio");
    expect(classifyAttachmentKind(new File([""], "demo.mp4", { type: "video/mp4" }))).toBe("video");
    expect(
      classifyAttachmentKind(new File([""], "archive.bin", { type: "application/octet-stream" })),
    ).toBe("binary");

    expect(formatFileSize(512)).toBe("512 B");
    expect(formatFileSize(2048)).toBe("2.0 KB");
    expect(formatFileSize(1.5 * 1024 * 1024)).toBe("1.5 MB");
  });

  it("renders image preview with fit/zoom controls, natural dimensions, size, and revokes blob URL on close", () => {
    const onClose = vi.fn();
    const imgFile = new File([new Uint8Array(2048)], "diagram.png", { type: "image/png" });
    const { unmount } = render(
      <ComposeAttachmentPreviewModal
        attachment={{ file: imgFile, path: "/state/grid/uploads/270101-diagram.png" }}
        onClose={onClose}
      />,
    );

    expect(screen.getByRole("dialog")).toBeInTheDocument();
    expect(screen.getByTestId("attachment-preview-size")).toHaveTextContent("2.0 KB");

    const img = screen.getByTestId("attachment-preview-image") as HTMLImageElement;
    expect(img).toHaveAttribute("src", "blob:test-preview-1");
    expect(img).toHaveAttribute("data-zoom-mode", "fit");

    Object.defineProperty(img, "naturalWidth", { value: 1280, configurable: true });
    Object.defineProperty(img, "naturalHeight", { value: 720, configurable: true });
    fireEvent.load(img);

    expect(screen.getByTestId("attachment-preview-dimensions")).toHaveTextContent("1280 × 720");

    // Toggle Fit -> 100% zoom, zoom in -> 150%, click back to Fit
    fireEvent.click(screen.getByTestId("attachment-preview-zoom-toggle"));
    expect(img).toHaveAttribute("data-zoom-mode", "1");
    expect(screen.getByTestId("attachment-preview-zoom-toggle")).toHaveTextContent("100%");

    fireEvent.click(screen.getByRole("button", { name: "Zoom in" }));
    expect(img).toHaveAttribute("data-zoom-mode", "1.5");
    expect(screen.getByTestId("attachment-preview-zoom-toggle")).toHaveTextContent("150%");

    fireEvent.click(screen.getByTestId("attachment-preview-zoom-toggle"));
    expect(img).toHaveAttribute("data-zoom-mode", "fit");

    // Backdrop click calls onClose
    fireEvent.click(screen.getByTestId("attachment-preview-backdrop"));
    expect(onClose).toHaveBeenCalledTimes(1);

    unmount();
    expect(revokeObjectUrlSpy).toHaveBeenCalledWith("blob:test-preview-1");
  });

  it("renders text/code files in scrollable monospace view and cleanly truncates very large files", async () => {
    const bigContent = "A".repeat(MAX_TEXT_PREVIEW_BYTES + 4096);
    const bigLog = new File([bigContent], "server.log", { type: "text/plain" });

    render(
      <ComposeAttachmentPreviewModal
        attachment={{ file: bigLog, path: "/state/grid/uploads/270101-server.log" }}
        onClose={vi.fn()}
      />,
    );

    expect(screen.getByTestId("attachment-preview-truncated")).toHaveTextContent("Showing first");
    await waitFor(() => {
      expect(screen.getByTestId("attachment-preview-text")).toBeInTheDocument();
    });
    expect(screen.getByTestId("attachment-preview-text").textContent?.length).toBe(
      MAX_TEXT_PREVIEW_BYTES,
    );
  });

  it("renders Markdown with Rendered/Raw toggle and strips raw HTML", async () => {
    const mdFile = new File(
      ["# Release Notes\n\n- Item **one**\n\n<script>alert(1)</script>"],
      "CHANGELOG.md",
      { type: "text/markdown" },
    );

    render(
      <ComposeAttachmentPreviewModal
        attachment={{ file: mdFile, path: "/state/grid/uploads/270101-CHANGELOG.md" }}
        onClose={vi.fn()}
      />,
    );

    await waitFor(() => {
      expect(screen.getByTestId("attachment-preview-markdown-rendered")).toBeInTheDocument();
    });
    const rendered = screen.getByTestId("attachment-preview-markdown-rendered");
    expect(rendered.querySelector("h1")).toHaveTextContent("Release Notes");
    expect(rendered.querySelector("strong")).toHaveTextContent("one");
    expect(rendered.querySelector("script")).toBeNull();

    // Switch to Raw monospace view
    fireEvent.click(screen.getByTestId("attachment-preview-md-raw"));
    expect(screen.queryByTestId("attachment-preview-markdown-rendered")).toBeNull();
    expect(screen.getByTestId("attachment-preview-text")).toHaveTextContent("# Release Notes");

    // Switch back to Rendered
    fireEvent.click(screen.getByTestId("attachment-preview-md-rendered"));
    expect(screen.getByTestId("attachment-preview-markdown-rendered")).toBeInTheDocument();
  });

  it("renders PDF in embedded iframe via blob URL", () => {
    const pdfFile = new File(["%PDF-1.7"], "design.pdf", { type: "application/pdf" });
    render(
      <ComposeAttachmentPreviewModal
        attachment={{ file: pdfFile, path: "/state/grid/uploads/270101-design.pdf" }}
        onClose={vi.fn()}
      />,
    );

    const iframe = screen.getByTestId("attachment-preview-pdf");
    expect(iframe.tagName).toBe("IFRAME");
    expect(iframe).toHaveAttribute("src", "blob:test-preview-1");
  });

  it("renders native audio and video controls via blob URLs", () => {
    const audioFile = new File(["mp3"], "voice.mp3", { type: "audio/mpeg" });
    const { rerender } = render(
      <ComposeAttachmentPreviewModal
        attachment={{ file: audioFile, path: "/state/grid/uploads/270101-voice.mp3" }}
        onClose={vi.fn()}
      />,
    );

    const audio = screen.getByTestId("attachment-preview-audio");
    expect(audio.tagName).toBe("AUDIO");
    expect(audio).toHaveAttribute("controls");
    expect(audio).toHaveAttribute("src", "blob:test-preview-1");

    const videoFile = new File(["mp4"], "recording.mp4", { type: "video/mp4" });
    rerender(
      <ComposeAttachmentPreviewModal
        attachment={{ file: videoFile, path: "/state/grid/uploads/270101-recording.mp4" }}
        onClose={vi.fn()}
      />,
    );

    const video = screen.getByTestId("attachment-preview-video");
    expect(video.tagName).toBe("VIDEO");
    expect(video).toHaveAttribute("controls");
    expect(video).toHaveAttribute("src", "blob:test-preview-2");
  });

  it("renders unknown/binary metadata card with Copy Path action and dismisses on Escape", async () => {
    const onClose = vi.fn();
    const binFile = new File([new Uint8Array(4096)], "bundle.tar.zst", {
      type: "application/zstd",
    });
    const uploadedPath = "/home/user/.local/state/grid/uploads/270101120000-bundle.tar.zst";

    render(
      <ComposeAttachmentPreviewModal
        attachment={{ file: binFile, path: uploadedPath }}
        onClose={onClose}
      />,
    );

    expect(screen.getByTestId("attachment-preview-binary")).toBeInTheDocument();
    expect(screen.getByTestId("attachment-preview-binary-mime")).toHaveTextContent(
      "application/zstd",
    );
    expect(screen.getByTestId("attachment-preview-binary-size")).toHaveTextContent("4.0 KB");
    expect(screen.getByTestId("attachment-preview-binary-path")).toHaveTextContent(uploadedPath);

    fireEvent.click(screen.getByTestId("attachment-preview-binary-copy-path"));
    expect(copyToClipboardMock).toHaveBeenCalledWith(uploadedPath);
    await waitFor(() => {
      expect(screen.getByTestId("attachment-preview-binary-copy-path")).toHaveTextContent(
        "Copied Path ✓",
      );
    });

    fireEvent.keyDown(document, { key: "Escape" });
    expect(onClose).toHaveBeenCalledTimes(1);
  });
});
