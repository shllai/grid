import { useCallback, useEffect, useId, useMemo, useRef, useState } from "react";
import { createPortal } from "react-dom";
import MarkdownIt from "markdown-it";
import { controlClass } from "@/components/control";
import { useFocusTrap } from "@/hooks/use-focus-trap";
import { useOccludes } from "@/hooks/use-occludes";
import { copyToClipboard } from "@/lib/clipboard";
import type { ComposeAttachment } from "@/lib/compose-draft-store";

const BTN = `${controlClass({ variant: "wide" })} min-h-[28px] coarse:min-h-[36px] px-2.5 text-[11px]`;

/** Maximum bytes read into the browser for text/code/markdown preview. */
export const MAX_TEXT_PREVIEW_BYTES = 256 * 1024; // 256 KiB

export type AttachmentPreviewKind =
  | "image"
  | "markdown"
  | "text"
  | "pdf"
  | "audio"
  | "video"
  | "binary";

const MARKDOWN_EXTS = new Set([".md", ".markdown", ".mdx"]);

const IMAGE_EXTS = new Set([
  ".png",
  ".jpg",
  ".jpeg",
  ".gif",
  ".webp",
  ".svg",
  ".bmp",
  ".avif",
  ".ico",
]);

const AUDIO_EXTS = new Set([".mp3", ".wav", ".ogg", ".flac", ".aac", ".m4a", ".opus"]);

const VIDEO_EXTS = new Set([".mp4", ".webm", ".mov", ".ogv", ".mkv", ".m4v"]);

const TEXT_EXTS = new Set([
  ".txt",
  ".log",
  ".json",
  ".jsonl",
  ".ndjson",
  ".yaml",
  ".yml",
  ".toml",
  ".ini",
  ".cfg",
  ".conf",
  ".env",
  ".csv",
  ".tsv",
  ".xml",
  ".html",
  ".htm",
  ".css",
  ".scss",
  ".less",
  ".js",
  ".jsx",
  ".mjs",
  ".cjs",
  ".ts",
  ".tsx",
  ".mts",
  ".cts",
  ".go",
  ".rs",
  ".py",
  ".rb",
  ".sh",
  ".bash",
  ".zsh",
  ".fish",
  ".ps1",
  ".sql",
  ".graphql",
  ".gql",
  ".proto",
  ".tf",
  ".hcl",
  ".c",
  ".h",
  ".cc",
  ".cpp",
  ".hpp",
  ".java",
  ".kt",
  ".swift",
  ".cs",
  ".php",
  ".lua",
  ".vim",
  ".diff",
  ".patch",
  ".dockerfile",
  ".gitignore",
  ".editorconfig",
]);

const TEXT_BASENAMES = new Set([
  "makefile",
  "dockerfile",
  "justfile",
  "readme",
  "license",
  "changelog",
  "procfile",
  "gemfile",
  "rakefile",
]);

function fileExtension(name: string): string {
  const base = name.split(/[/\\]/).pop() ?? name;
  const dot = base.lastIndexOf(".");
  if (dot <= 0) return "";
  return base.slice(dot).toLowerCase();
}

function fileBasenameLower(name: string): string {
  return (name.split(/[/\\]/).pop() ?? name).toLowerCase();
}

/**
 * Classify an uploaded `File` into its preview modality using MIME type first
 * and filename extension fallbacks for empty/generic `application/octet-stream`.
 */
export function classifyAttachmentKind(file: Pick<File, "name" | "type">): AttachmentPreviewKind {
  const mime = (file.type || "").split(";")[0].trim().toLowerCase();
  const ext = fileExtension(file.name);
  const base = fileBasenameLower(file.name);

  if (mime.startsWith("image/")) return "image";
  if (mime === "application/pdf") return "pdf";
  if (mime.startsWith("audio/")) return "audio";
  if (mime.startsWith("video/")) return "video";
  if (mime === "text/markdown" || mime === "text/x-markdown" || MARKDOWN_EXTS.has(ext)) {
    return "markdown";
  }
  if (
    mime.startsWith("text/") ||
    mime === "application/json" ||
    mime.endsWith("+json") ||
    mime === "application/xml" ||
    mime.endsWith("+xml") ||
    mime === "application/yaml" ||
    mime === "application/x-yaml" ||
    mime === "application/javascript" ||
    mime === "application/typescript" ||
    mime === "application/x-sh" ||
    mime === "application/toml"
  ) {
    return "text";
  }

  // Fallback for missing or generic MIME types from OS drag/file pickers.
  if (mime === "" || mime === "application/octet-stream") {
    if (IMAGE_EXTS.has(ext)) return "image";
    if (ext === ".pdf") return "pdf";
    if (AUDIO_EXTS.has(ext)) return "audio";
    if (VIDEO_EXTS.has(ext)) return "video";
    if (TEXT_EXTS.has(ext) || TEXT_BASENAMES.has(base)) return "text";
  }

  return "binary";
}

/** Human-readable byte size string (e.g. `512 B`, `12.4 KB`, `3.1 MB`). */
export function formatFileSize(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes < 0) return "0 B";
  if (bytes < 1024) return `${Math.round(bytes)} B`;
  const kb = bytes / 1024;
  if (kb < 1024) return `${kb >= 100 ? Math.round(kb) : kb.toFixed(1)} KB`;
  const mb = kb / 1024;
  if (mb < 1024) return `${mb >= 100 ? Math.round(mb) : mb.toFixed(1)} MB`;
  const gb = mb / 1024;
  return `${gb.toFixed(2)} GB`;
}

// Safe Markdown renderer (raw HTML disabled; links open safely in new tab).
const mdRenderer = new MarkdownIt({ html: false, linkify: true });
mdRenderer.renderer.rules.link_open = (tokens, index, options, _env, self) => {
  tokens[index].attrSet("target", "_blank");
  tokens[index].attrSet("rel", "noopener noreferrer");
  return self.renderToken(tokens, index, options);
};

async function readBoundedText(file: File, maxBytes: number): Promise<string> {
  const slice = file.size > maxBytes ? file.slice(0, maxBytes) : file;
  if (typeof slice.text === "function") {
    return slice.text();
  }
  return new Promise<string>((resolve, reject) => {
    const reader = new FileReader();
    reader.onload = () => resolve(typeof reader.result === "string" ? reader.result : "");
    reader.onerror = () => reject(reader.error ?? new Error("Failed to read file"));
    reader.readAsText(slice);
  });
}

const IMAGE_ZOOM_STEPS = [0.5, 1, 1.5, 2, 3] as const;

export function ComposeAttachmentPreviewModal({
  attachment,
  onClose,
}: {
  attachment: ComposeAttachment;
  onClose: () => void;
}) {
  const { file, path } = attachment;
  const kind = useMemo(() => classifyAttachmentKind(file), [file]);
  const titleId = useId();
  const modalRef = useRef<HTMLDivElement>(null);
  const closeRef = useRef<HTMLButtonElement>(null);
  const openerRef = useRef<HTMLElement | null>(
    typeof document !== "undefined" && document.activeElement instanceof HTMLElement
      ? document.activeElement
      : null,
  );

  useOccludes("modal", true);
  useFocusTrap(modalRef, true, onClose, closeRef);

  useEffect(() => {
    const opener = openerRef.current;
    return () => {
      if (opener && opener.isConnected) {
        opener.focus();
      }
    };
  }, []);

  // Blob URL for media/PDF/image previews — created and revoked locally so
  // the modal owns its lifecycle independent of the chip strip.
  const needsBlobUrl =
    kind === "image" || kind === "pdf" || kind === "audio" || kind === "video";
  const [blobUrl, setBlobUrl] = useState<string | null>(null);
  useEffect(() => {
    if (!needsBlobUrl) {
      setBlobUrl(null);
      return;
    }
    const url = URL.createObjectURL(file);
    setBlobUrl(url);
    return () => {
      URL.revokeObjectURL(url);
    };
  }, [file, needsBlobUrl]);

  // Image fit/zoom & natural dimensions state
  const [imageDims, setImageDims] = useState<{ width: number; height: number } | null>(null);
  const [imageZoom, setImageZoom] = useState<"fit" | number>("fit");
  useEffect(() => {
    setImageDims(null);
    setImageZoom("fit");
  }, [file]);

  // Text / Markdown bounded read state
  const [textContent, setTextContent] = useState<string | null>(null);
  const [textError, setTextError] = useState<string | null>(null);
  const [markdownMode, setMarkdownMode] = useState<"rendered" | "raw">("rendered");
  const isTruncated = (kind === "text" || kind === "markdown") && file.size > MAX_TEXT_PREVIEW_BYTES;

  useEffect(() => {
    if (kind !== "text" && kind !== "markdown") {
      setTextContent(null);
      setTextError(null);
      return;
    }
    let cancelled = false;
    setTextContent(null);
    setTextError(null);
    setMarkdownMode("rendered");
    void readBoundedText(file, MAX_TEXT_PREVIEW_BYTES)
      .then((content) => {
        if (!cancelled) setTextContent(content);
      })
      .catch((err: unknown) => {
        if (!cancelled) {
          setTextError(err instanceof Error ? err.message : "Unable to read file text.");
        }
      });
    return () => {
      cancelled = true;
    };
  }, [file, kind]);

  const renderedMarkdownHtml = useMemo(() => {
    if (kind !== "markdown" || textContent === null) return "";
    return mdRenderer.render(textContent);
  }, [kind, textContent]);

  // Copy path feedback
  const [copiedPath, setCopiedPath] = useState(false);
  const copyTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  useEffect(() => {
    return () => {
      if (copyTimerRef.current !== null) clearTimeout(copyTimerRef.current);
    };
  }, []);

  const handleCopyPath = useCallback(() => {
    void copyToClipboard(path).then(() => {
      setCopiedPath(true);
      if (copyTimerRef.current !== null) clearTimeout(copyTimerRef.current);
      copyTimerRef.current = setTimeout(() => setCopiedPath(false), 1800);
    });
  }, [path]);

  const zoomStep = (direction: -1 | 1) => {
    setImageZoom((prev) => {
      if (prev === "fit") return direction > 0 ? 1 : 0.5;
      const idx = IMAGE_ZOOM_STEPS.findIndex((s) => s >= prev);
      const currentIdx = idx === -1 ? IMAGE_ZOOM_STEPS.length - 1 : idx;
      const nextIdx = Math.min(
        IMAGE_ZOOM_STEPS.length - 1,
        Math.max(0, currentIdx + direction),
      );
      return IMAGE_ZOOM_STEPS[nextIdx];
    });
  };

  const sizeLabel = formatFileSize(file.size);
  const mimeLabel = file.type || "application/octet-stream";

  const content = (
    <div
      data-testid="attachment-preview-backdrop"
      className="fixed inset-0 z-50 flex items-center justify-center bg-black/65 sm:p-4"
      onClick={(e) => {
        if (e.target === e.currentTarget) onClose();
      }}
    >
      <div
        ref={modalRef}
        role="dialog"
        aria-modal="true"
        aria-labelledby={titleId}
        tabIndex={-1}
        data-testid="attachment-preview-modal"
        data-preview-kind={kind}
        className="flex h-full w-full flex-col overflow-hidden bg-bg-primary text-xs shadow-2xl outline-none pt-[env(safe-area-inset-top)] pb-[env(safe-area-inset-bottom)] sm:h-[min(86vh,860px)] sm:w-[min(1120px,94vw)] sm:rounded-lg sm:border sm:border-border sm:pt-0 sm:pb-0"
      >
        <header className="flex flex-wrap items-center justify-between gap-2 border-b border-border bg-bg-chrome px-3 py-2 font-mono">
          <div className="flex min-w-0 flex-1 flex-wrap items-center gap-2">
            <h2 id={titleId} className="min-w-0 truncate text-xs font-bold text-text-primary">
              {file.name}
            </h2>
            <span
              data-testid="attachment-preview-size"
              className="shrink-0 rounded border border-border bg-bg-inset px-1.5 py-0.5 text-[10px] text-text-secondary"
            >
              {sizeLabel}
            </span>
            {kind === "image" && imageDims && (
              <span
                data-testid="attachment-preview-dimensions"
                className="shrink-0 rounded border border-border bg-bg-inset px-1.5 py-0.5 text-[10px] text-text-secondary"
              >
                {imageDims.width} × {imageDims.height}
              </span>
            )}
            <span className="hidden sm:inline shrink-0 rounded border border-border/60 bg-bg-inset px-1.5 py-0.5 text-[10px] text-text-muted">
              {mimeLabel}
            </span>
          </div>

          <div className="flex shrink-0 flex-wrap items-center gap-1.5">
            {kind === "image" && (
              <div className="flex items-center gap-1" data-testid="attachment-preview-zoom-controls">
                <button
                  type="button"
                  aria-label="Zoom out"
                  onClick={() => zoomStep(-1)}
                  className={BTN}
                >
                  −
                </button>
                <button
                  type="button"
                  data-testid="attachment-preview-zoom-toggle"
                  onClick={() => setImageZoom((z) => (z === "fit" ? 1 : "fit"))}
                  className={BTN}
                >
                  {imageZoom === "fit" ? "Fit" : `${Math.round(imageZoom * 100)}%`}
                </button>
                <button
                  type="button"
                  aria-label="Zoom in"
                  onClick={() => zoomStep(1)}
                  className={BTN}
                >
                  +
                </button>
              </div>
            )}

            {kind === "markdown" && (
              <div
                className="flex items-center rounded border border-border overflow-hidden"
                role="group"
                aria-label="Markdown view mode"
              >
                <button
                  type="button"
                  data-testid="attachment-preview-md-rendered"
                  aria-pressed={markdownMode === "rendered"}
                  onClick={() => setMarkdownMode("rendered")}
                  className={`px-2 py-1 text-[11px] font-mono transition-colors ${
                    markdownMode === "rendered"
                      ? "bg-accent/20 text-text-primary font-semibold"
                      : "bg-bg-card text-text-secondary hover:text-text-primary"
                  }`}
                >
                  Rendered
                </button>
                <button
                  type="button"
                  data-testid="attachment-preview-md-raw"
                  aria-pressed={markdownMode === "raw"}
                  onClick={() => setMarkdownMode("raw")}
                  className={`px-2 py-1 text-[11px] font-mono border-l border-border transition-colors ${
                    markdownMode === "raw"
                      ? "bg-accent/20 text-text-primary font-semibold"
                      : "bg-bg-card text-text-secondary hover:text-text-primary"
                  }`}
                >
                  Raw
                </button>
              </div>
            )}

            {kind === "pdf" && blobUrl && (
              <a
                href={blobUrl}
                target="_blank"
                rel="noopener noreferrer"
                className={BTN}
              >
                Open in new tab ↗
              </a>
            )}

            <button
              type="button"
              data-testid="attachment-preview-copy-path"
              onClick={handleCopyPath}
              className={BTN}
            >
              {copiedPath ? "Copied ✓" : "Copy Path"}
            </button>

            <button
              ref={closeRef}
              type="button"
              aria-label="Close preview"
              onClick={onClose}
              className={BTN}
            >
              ✕ Close
            </button>
          </div>
        </header>

        <div className="min-h-0 flex-1 flex flex-col overflow-hidden bg-bg-inset">
          {kind === "image" && blobUrl && (
            <div
              data-testid="attachment-preview-image-viewport"
              className="flex-1 min-h-0 overflow-auto flex items-center justify-center p-4"
            >
              <img
                src={blobUrl}
                alt={file.name}
                data-testid="attachment-preview-image"
                data-zoom-mode={imageZoom === "fit" ? "fit" : String(imageZoom)}
                onClick={() => setImageZoom((z) => (z === "fit" ? 1 : "fit"))}
                onLoad={(e) => {
                  const img = e.currentTarget;
                  if (img.naturalWidth > 0 && img.naturalHeight > 0) {
                    setImageDims({ width: img.naturalWidth, height: img.naturalHeight });
                  }
                }}
                style={
                  imageZoom === "fit"
                    ? undefined
                    : imageDims
                      ? {
                          width: `${Math.round(imageDims.width * imageZoom)}px`,
                          height: `${Math.round(imageDims.height * imageZoom)}px`,
                          maxWidth: "none",
                          maxHeight: "none",
                        }
                      : {
                          transform: `scale(${imageZoom})`,
                          transformOrigin: "center center",
                          maxWidth: "none",
                          maxHeight: "none",
                        }
                }
                className={
                  imageZoom === "fit"
                    ? "max-h-full max-w-full object-contain rounded cursor-zoom-in"
                    : "rounded cursor-zoom-out shrink-0"
                }
              />
            </div>
          )}

          {(kind === "text" || kind === "markdown") && (
            <>
              {isTruncated && (
                <div
                  data-testid="attachment-preview-truncated"
                  className="shrink-0 border-b border-border bg-bg-card px-3 py-1.5 font-mono text-[11px] text-amber-400"
                >
                  Showing first {formatFileSize(MAX_TEXT_PREVIEW_BYTES)} of {sizeLabel} — file truncated for preview.
                </div>
              )}
              {textError ? (
                <div className="flex flex-1 items-center justify-center p-6 text-signal-red font-mono">
                  {textError}
                </div>
              ) : textContent === null ? (
                <div className="flex flex-1 items-center justify-center p-6 text-text-secondary font-mono">
                  Loading preview…
                </div>
              ) : kind === "markdown" && markdownMode === "rendered" ? (
                <div
                  data-testid="attachment-preview-markdown-rendered"
                  className="flex-1 min-h-0 overflow-auto p-4 sm:p-6 bg-bg-primary text-text-primary text-sm leading-relaxed break-words [&_a]:text-accent [&_a]:underline [&_code]:font-mono [&_code]:text-xs [&_code]:rounded [&_code]:bg-bg-inset [&_code]:px-1 [&_code]:py-0.5 [&_h1]:text-lg [&_h1]:font-bold [&_h1]:my-2 [&_h2]:text-base [&_h2]:font-semibold [&_h2]:my-2 [&_h3]:text-sm [&_h3]:font-semibold [&_h3]:my-1.5 [&_li]:ml-5 [&_ol]:list-decimal [&_p]:my-2 [&_pre]:overflow-x-auto [&_pre]:rounded [&_pre]:bg-bg-inset [&_pre]:p-3 [&_pre_code]:bg-transparent [&_pre_code]:p-0 [&_ul]:list-disc [&_blockquote]:border-l-2 [&_blockquote]:border-border [&_blockquote]:pl-3 [&_blockquote]:text-text-secondary"
                  dangerouslySetInnerHTML={{ __html: renderedMarkdownHtml }}
                />
              ) : (
                <pre
                  data-testid="attachment-preview-text"
                  className="flex-1 min-h-0 overflow-auto p-4 bg-bg-primary font-mono text-xs leading-relaxed text-text-primary whitespace-pre-wrap break-words"
                >
                  {textContent}
                </pre>
              )}
            </>
          )}

          {kind === "pdf" && blobUrl && (
            <iframe
              title={`Preview ${file.name}`}
              src={blobUrl}
              data-testid="attachment-preview-pdf"
              className="min-h-0 w-full flex-1 border-0 bg-bg-primary"
            />
          )}

          {kind === "audio" && blobUrl && (
            <div className="flex flex-1 flex-col items-center justify-center gap-4 p-6">
              <div className="w-full max-w-lg rounded-lg border border-border bg-bg-card p-5 space-y-3">
                <div className="font-mono text-sm font-medium text-text-primary truncate">
                  {file.name}
                </div>
                <div className="font-mono text-[11px] text-text-secondary">
                  {mimeLabel} · {sizeLabel}
                </div>
                <audio
                  controls
                  src={blobUrl}
                  data-testid="attachment-preview-audio"
                  className="w-full"
                />
              </div>
            </div>
          )}

          {kind === "video" && blobUrl && (
            <div className="flex flex-1 items-center justify-center p-4 overflow-hidden bg-black/80">
              <video
                controls
                src={blobUrl}
                data-testid="attachment-preview-video"
                className="max-h-full max-w-full rounded"
              />
            </div>
          )}

          {kind === "binary" && (
            <div className="flex flex-1 items-center justify-center p-4 sm:p-6 overflow-auto">
              <div
                data-testid="attachment-preview-binary"
                className="w-full max-w-lg rounded-lg border border-border bg-bg-card p-5 space-y-4 font-mono"
              >
                <div className="space-y-1">
                  <div className="text-[10px] uppercase tracking-wider text-text-muted">
                    Binary / Unknown File
                  </div>
                  <div className="text-sm font-semibold text-text-primary break-all">
                    {file.name}
                  </div>
                </div>

                <dl className="grid grid-cols-[auto_1fr] gap-x-4 gap-y-2 text-xs">
                  <dt className="text-text-secondary">MIME type</dt>
                  <dd data-testid="attachment-preview-binary-mime" className="text-text-primary break-all">
                    {mimeLabel}
                  </dd>
                  <dt className="text-text-secondary">Size</dt>
                  <dd data-testid="attachment-preview-binary-size" className="text-text-primary">
                    {sizeLabel}
                  </dd>
                  <dt className="text-text-secondary">Uploaded path</dt>
                  <dd
                    data-testid="attachment-preview-binary-path"
                    className="text-text-primary break-all select-all"
                  >
                    {path}
                  </dd>
                </dl>

                <div className="pt-1 flex items-center gap-2">
                  <button
                    type="button"
                    data-testid="attachment-preview-binary-copy-path"
                    onClick={handleCopyPath}
                    className={BTN}
                  >
                    {copiedPath ? "Copied Path ✓" : "Copy Path"}
                  </button>
                </div>
              </div>
            </div>
          )}
        </div>
      </div>
    </div>
  );

  if (typeof document === "undefined") return content;
  return createPortal(content, document.body);
}
