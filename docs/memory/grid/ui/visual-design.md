---
type: memory
description: "Theme palette projection, reusable control sizing, pressed-state composition, signal colors and visual checks."
---
# Visual design and control states

**Domain**: grid/ui

## Palette and scope

`app/frontend/src/themes.ts` maps theme palette keys to CSS variables. `globals.css` supplies the utility names used by React and the theme-dependent shadow pairs. Keep chrome surfaces, body text, secondary text and semantic signal colors distinct. The terminal [renderer](/grid/ui/grid-terminal.md) also consumes theme data when building its ANSI palette. Host identity colors come from `lib/host-colors.ts` and `instance-accent.ts`.

## Control state composition

`components/control.tsx` centralizes the class selection used by toolbar controls. Its latch vocabulary expresses **pressed** with depth and **on** with green ink. A selected toggle composes these pieces.

- The base contributes dimensions, shape, layout and border width. Keep competing hover colors out of this layer.
- The resting arm provides secondary text, normal border color and hover colors.
- The latched arm replaces the resting arm. `LATCHED_WELL` combines `rk-latch-well`, `bg-bg-well` and `text-accent-green-ink`. The bordered variant adds `border-border-pressed`. The theme computes green ink for at least 3:1 contrast against the well.

Appending the latched colors to the rest colors makes the winner depend on compiled CSS order. Use the pressed state of `controlClass` when the button represents a persistent toggle.

## Sizing and inspection

Square bar icon buttons measure 28 px on fine pointers and 40 px on coarse pointers (`Control` `variant="icon"`, default `box="square"`). Labeled bar buttons and chips carrying their own border (`box="auto"` / `box="height"`) use the same total height. The inner segments of bordered groups (`variant="segment"`) use 26 and 38 px so the two border pixels keep the outer boxes aligned. The top bar, Pane Tab Bar, Tab Toolbar, and Compose Strip all compose `Control` on this shared height axis so every bar keeps one uniform control height on desktop and preserves the 40 px coarse touch floor on mobile. Keep these dimensions aligned with `--ctl-h-bar` and `--ctl-h-bar-coarse`.

The dev-only `/__controls` route shows the component gallery. Theme regression tests live alongside `themes.ts`, `signal-color-tokens.test.ts` and `globals.flair.test.ts`. Check resting, hover, keyboard focus and latched states for both pointer densities.
