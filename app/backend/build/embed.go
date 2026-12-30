package build

import "embed"

// CodeBridge embeds the packaged grid-code-bridge VSIX and its VERSION sidecar
// (app/code-bridge build output copied here at build time).
// During development, the codebridge/ directory contains only .gitkeep, making the FS effectively empty.
//
//go:embed all:codebridge
var CodeBridge embed.FS

// TmuxConfig holds the embedded default tmux.conf.
// Copied from configs/tmux/default.conf at build time (and by scripts/dev.sh for development).
//
//go:embed tmux.conf
var TmuxConfig []byte
