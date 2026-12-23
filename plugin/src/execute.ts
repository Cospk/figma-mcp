import type { ExecuteResult, RollbackReport } from "./types.ts";

const FALLBACK_FONTS = ["Inter", "PingFang SC"];

const SNAPSHOT_KEYS = [
  "name",
  "x",
  "y",
  "visible",
  "opacity",
  "cornerRadius",
  "fills",
  "strokes",
  "strokeWeight",
  "layoutMode",
  "itemSpacing",
  "paddingTop",
  "paddingRight",
  "paddingBottom",
  "paddingLeft",
  "primaryAxisAlignItems",
  "counterAxisAlignItems",
  "characters",
  "fontName",
  "fontSize",
] as const;

interface NodeSnapshot {
  node: any;
  width?: number;
  height?: number;
  props: Record<string, any>;
}

function cloneValue<T>(v: T): T {
  if (v === null || typeof v !== "object") return v;
  if (Array.isArray(v)) return v.map((item) => cloneValue(item)) as unknown as T;
  const copy: Record<string, any> = {};
  for (const key of Object.keys(v as Record<string, any>)) {
    copy[key] = cloneValue((v as Record<string, any>)[key]);
  }
  return copy as T;
}

export function hexToRgb(hex: string): { r: number; g: number; b: number } {
  const clean = hex.replace(/^#/, "").trim();
  const full =
    clean.length === 3
      ? clean
          .split("")
          .map((c) => c + c)
          .join("")
      : clean;
  const num = parseInt(full, 16);
  return {
    r: ((num >> 16) & 255) / 255,
    g: ((num >> 8) & 255) / 255,
    b: (num & 255) / 255,
  };
}

export interface FrameOptions {
  name?: string;
  width?: number;
  height?: number;
  x?: number;
  y?: number;
  fill?: string;
  cornerRadius?: number;
}

export interface TextOptions {
  text: string;
  fontSize?: number;
  fontFamily?: string;
  fontStyle?: string;
  fill?: string;
  name?: string;
}

export interface AutoLayoutOptions {
  direction?: "HORIZONTAL" | "VERTICAL";
  padding?: number;
  gap?: number;
  primaryAlign?: "MIN" | "CENTER" | "MAX" | "SPACE_BETWEEN";
  counterAlign?: "MIN" | "CENTER" | "MAX" | "BASELINE";
}

export async function loadFontWithFallback(
  figma: any,
  family: string,
  style: string,
  fontCache: Set<string>,
  warnings: string[],
): Promise<{ family: string; style: string }> {
  const candidates = [family, ...FALLBACK_FONTS.filter((f) => f !== family)];
  for (let i = 0; i < candidates.length; i++) {
    const candidate = candidates[i];
    const cacheKey = `${candidate}:${style}`;
    if (fontCache.has(cacheKey)) {
      return { family: candidate, style };
    }
    try {
      await figma.loadFontAsync({ family: candidate, style });
      fontCache.add(cacheKey);
      if (i > 0) {
        warnings.push(`Font "${family}" unavailable; fell back to "${candidate}" (${style}).`);
      }
      return { family: candidate, style };
    } catch {
      // try next fallback font
    }
  }
  warnings.push(`Failed to load font "${family}" (${style}) and fallbacks.`);
  return { family, style };
}

function buildNextAction(
  message: string,
  isSyntaxError: boolean,
  rollback: RollbackReport,
): string {
  if (rollback.status === "partial") {
    return `Partial rollback: failed to remove node(s) [${rollback.failed_node_ids.join(", ")}]. Call figma_delete_nodes to clean up leftover nodes, inspect with figma_get_context, then fix and retry.`;
  }
  if (isSyntaxError) {
    return "Fix the JavaScript syntax error (zero writes occurred) and retry figma_execute.";
  }
  if (/font/i.test(message)) {
    return "Call helpers.ensureFonts([...]) or use helpers.createText(...) with an available font (e.g. Inter / PingFang SC), then retry figma_execute.";
  }
  return "All newly created nodes were rolled back in LIFO order. Fix the script error and retry figma_execute.";
}

/**
 * Executes an async JS snippet inside the Figma Plugin sandbox with syntax pre-check,
 * lightweight helpers (including snapshot for existing node mutations), cached font
 * loading/fallback, and LIFO rollback with structured reporting on error.
 */
export async function executeScript(
  figma: any,
  code: string,
  fontCache: Set<string>,
): Promise<ExecuteResult> {
  const warnings: string[] = [];
  const trackedNodes: any[] = [];
  const snapshots: NodeSnapshot[] = [];
  const initialTopLevel = new Set<any>(
    Array.isArray(figma.currentPage?.children) ? figma.currentPage.children : [],
  );

  // Pre-check JS syntax before touching the canvas so syntax errors guarantee zero writes.
  let fn: (...args: any[]) => Promise<any>;
  try {
    const AsyncFunction = Object.getPrototypeOf(async function () {}).constructor;
    fn = new AsyncFunction("figma", "helpers", code);
  } catch (err: any) {
    const message = err instanceof Error ? err.message : String(err);
    const rollback: RollbackReport = {
      status: "complete",
      removed_nodes: 0,
      failed_node_ids: [],
      untracked_mutation_warning: false,
    };
    const nextAction = buildNextAction(message, true, rollback);
    return {
      ok: false,
      created: [],
      warnings,
      rolled_back_count: 0,
      rollback,
      next_action: nextAction,
      error: {
        code: "SCRIPT_ERROR",
        message: `Syntax error: ${message}`,
        hint: nextAction,
      },
    };
  }

  const track = <T>(node: T): T => {
    if (node && !trackedNodes.includes(node)) {
      trackedNodes.push(node);
    }
    return node;
  };

  const snapshot = <T>(node: T): T => {
    if (!node || typeof node !== "object") return node;
    const n = node as any;
    const props: Record<string, any> = {};
    for (const key of SNAPSHOT_KEYS) {
      if (key in n && n[key] !== undefined) {
        props[key] = cloneValue(n[key]);
      }
    }
    snapshots.push({
      node: n,
      width: typeof n.width === "number" ? n.width : undefined,
      height: typeof n.height === "number" ? n.height : undefined,
      props,
    });
    return node;
  };

  const helpers = {
    hexToRgb,
    track,
    snapshot,
    async ensureFonts(families: string[], style = "Regular") {
      const loaded: Array<{ family: string; style: string }> = [];
      for (const fam of families) {
        loaded.push(await loadFontWithFallback(figma, fam, style, fontCache, warnings));
      }
      return loaded;
    },
    async createFrame(opts: FrameOptions = {}) {
      const frame = figma.createFrame();
      if (opts.name) frame.name = opts.name;
      if (typeof opts.width === "number" || typeof opts.height === "number") {
        frame.resize(opts.width ?? frame.width, opts.height ?? frame.height);
      }
      if (typeof opts.x === "number") frame.x = opts.x;
      if (typeof opts.y === "number") frame.y = opts.y;
      if (opts.fill) {
        frame.fills = [{ type: "SOLID", color: hexToRgb(opts.fill) }];
      }
      if (typeof opts.cornerRadius === "number") {
        frame.cornerRadius = opts.cornerRadius;
      }
      return track(frame);
    },
    async createText(opts: TextOptions) {
      const family = opts.fontFamily ?? "Inter";
      const style = opts.fontStyle ?? "Regular";
      const loaded = await loadFontWithFallback(figma, family, style, fontCache, warnings);
      const node = figma.createText();
      node.fontName = loaded;
      node.characters = opts.text;
      if (opts.name) node.name = opts.name;
      if (typeof opts.fontSize === "number") node.fontSize = opts.fontSize;
      if (opts.fill) {
        node.fills = [{ type: "SOLID", color: hexToRgb(opts.fill) }];
      }
      return track(node);
    },
    applyAutoLayout(frame: any, opts: AutoLayoutOptions = {}) {
      frame.layoutMode = opts.direction ?? "VERTICAL";
      if (typeof opts.padding === "number") {
        frame.paddingTop = opts.padding;
        frame.paddingRight = opts.padding;
        frame.paddingBottom = opts.padding;
        frame.paddingLeft = opts.padding;
      }
      if (typeof opts.gap === "number") {
        frame.itemSpacing = opts.gap;
      }
      if (opts.primaryAlign) frame.primaryAxisAlignItems = opts.primaryAlign;
      if (opts.counterAlign) frame.counterAxisAlignItems = opts.counterAlign;
      return frame;
    },
  };

  try {
    const result = await fn(figma, helpers);

    const created = collectNewNodes(figma, initialTopLevel, trackedNodes).map((n) => ({
      id: n.id,
      name: n.name,
      type: n.type,
      ...(typeof n.width === "number" ? { width: n.width } : {}),
      ...(typeof n.height === "number" ? { height: n.height } : {}),
    }));

    return {
      ok: true,
      result,
      created,
      warnings,
      rolled_back_count: 0,
    };
  } catch (err: any) {
    // 1. Remove newly created nodes in LIFO order, collecting any partial failures.
    const toRollback = collectNewNodes(figma, initialTopLevel, trackedNodes);
    let removedNodes = 0;
    const failedNodeIds: string[] = [];
    for (let i = toRollback.length - 1; i >= 0; i--) {
      const node = toRollback[i];
      if (!node || typeof node.remove !== "function") continue;
      try {
        node.remove();
        removedNodes++;
      } catch {
        failedNodeIds.push(typeof node.id === "string" ? node.id : `unknown_${i}`);
      }
    }

    // 2. Restore snapshotted existing nodes in LIFO order.
    let untrackedWarning = false;
    for (let i = snapshots.length - 1; i >= 0; i--) {
      const snap = snapshots[i];
      try {
        for (const [key, val] of Object.entries(snap.props)) {
          snap.node[key] = cloneValue(val);
        }
        if (
          typeof snap.width === "number" &&
          typeof snap.height === "number" &&
          typeof snap.node.resize === "function"
        ) {
          snap.node.resize(snap.width, snap.height);
        }
      } catch {
        untrackedWarning = true;
      }
    }

    const rollback: RollbackReport = {
      status: failedNodeIds.length > 0 ? "partial" : "complete",
      removed_nodes: removedNodes,
      failed_node_ids: failedNodeIds,
      untracked_mutation_warning: untrackedWarning || snapshots.length === 0 && initialTopLevel.size > 0,
    };

    const message = err instanceof Error ? err.message : String(err);
    const nextAction = buildNextAction(message, false, rollback);

    return {
      ok: false,
      created: [],
      warnings,
      rolled_back_count: removedNodes,
      rollback,
      next_action: nextAction,
      error: {
        code: "SCRIPT_ERROR",
        message,
        hint: nextAction,
      },
    };
  }
}

function collectNewNodes(figma: any, initialTopLevel: Set<any>, tracked: any[]): any[] {
  const seen = new Set<any>();
  const out: any[] = [];
  for (const n of tracked) {
    if (n && !seen.has(n)) {
      seen.add(n);
      out.push(n);
    }
  }
  const currentChildren: any[] = Array.isArray(figma.currentPage?.children) ? figma.currentPage.children : [];
  for (const n of currentChildren) {
    if (!initialTopLevel.has(n) && !seen.has(n)) {
      seen.add(n);
      out.push(n);
    }
  }
  return out;
}
