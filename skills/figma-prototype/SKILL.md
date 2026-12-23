---
name: figma-prototype
description: Use when reading, designing, drawing, updating, screenshotting, or exporting UI prototypes in Figma via the local figma-mcp server (figma_status, figma_get_context, figma_execute, figma_screenshot, etc.).
---

# figma-prototype Skill

Use this guide whenever an AI agent (**Codex / Gemini / Antigravity**) reads, draws, or reviews UI prototypes in Figma through the local `figma-mcp` server.

## 1. Golden Workflow (Read → Plan → Batch Write → Visual Verify)

1. **Check connection & revision**: call `figma_status` first.
   - Confirm the target file is connected and note its `file_key` and current `revision`.
   - If disconnected, tell the user to open Figma Desktop and run `Plugins → Development → figma-mcp Bridge` (headless background mode, no popup window). Run `figma-mcp doctor` if needed.
2. **Read cheaply (avoid 64KB truncation)**:
   - Call `figma_get_context` with `depth: 1` first to get top-level frames and the latest `revision`.
   - Only drill down with `node_id` + `depth: 2–3` for the specific screen you are editing.
   - Use `figma_get_selection` when the user says "change this / selected element".
   - Use `figma_get_tokens` before creating new screens so colors/text styles stay consistent.
3. **Batch write with `figma_execute` + optimistic lock**:
   - Prefer **1 batched `figma_execute` call** per screen/component instead of many small updates.
   - Always pass `expected_revision` (from your latest read tool).
   - If `STALE_REVISION` is returned, **do not retry blindly**: call `figma_get_context` to refresh state and revision, then reapply cleanly.
   - Before mutating **existing** nodes, call `helpers.snapshot(node)` (or clone-on-write) so thrown errors restore properties in LIFO order.
   - Use the built-in helpers:
     - `helpers.createFrame({ name, width, height, x, y, fill, cornerRadius })`
     - `helpers.applyAutoLayout(frame, { direction, padding, gap, primaryAlign, counterAlign })`
     - `helpers.createText({ text, fontSize, fontFamily, fontStyle, fill, name })`
     - `helpers.ensureFonts(families, style)` (caches fonts, falls back to `Inter` / `PingFang SC`)
     - `helpers.snapshot(node)` / `helpers.track(node)` / `helpers.hexToRgb(hex)`
4. **Verify visually**:
   - After drawing or major layout edits, call `figma_screenshot` on the modified `node_id` (not the whole page) to check alignment, clipping, overlap, and Chinese/English text wrapping.
   - To save tokens when you only need the exported file path, pass `return_image: false` (or `scale: 1`).
5. **Handle errors via `next_action` & `rollback`**:
   - `SCRIPT_ERROR` with `rollback.status: "complete"` → canvas is clean; fix the JS error and retry.
   - `SCRIPT_ERROR` with `rollback.status: "partial"` → delete any IDs listed in `rollback.failed_node_ids` using `figma_delete_nodes`, re-read context, then retry.
   - Syntax errors fail during pre-check with **zero writes**.

## 2. Multi-Agent Concurrency Rule

- Follow **single-writer, multi-reader**: designate one agent to mutate a given `file_key`; other agents should only call read/screenshot tools to review.
- Different `file_key` files can be edited concurrently without blocking each other.

## 3. Small Edits vs New Screens

- Small text/visibility/position/color tweaks → `figma_update_nodes` (safer, cheaper).
- Cleanup of known node IDs → `figma_delete_nodes`.
- New screens, Auto Layout hierarchies, or multi-node refactors → `figma_execute`.
- Exporting icons/images to a repo → `figma_export_assets` (filenames are sanitized automatically).
