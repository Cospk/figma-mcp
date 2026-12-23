export interface SerializedResult {
  tree: Record<string, any>;
  truncated: boolean;
  hint?: string;
}

const DEFAULT_MAX_BYTES = 64 * 1024;

/**
 * Compresses a Figma node tree to only the fields useful for LLM layout/style reasoning.
 */
export function serializeNode(node: any, maxDepth: number, depth = 0): Record<string, any> {
  const out: Record<string, any> = {
    id: node.id,
    name: node.name,
    type: node.type,
  };

  if (typeof node.visible === "boolean" && !node.visible) out.visible = false;
  if (typeof node.x === "number") out.x = round(node.x);
  if (typeof node.y === "number") out.y = round(node.y);
  if (typeof node.width === "number") out.width = round(node.width);
  if (typeof node.height === "number") out.height = round(node.height);

  if (node.layoutMode && node.layoutMode !== "NONE") {
    out.layoutMode = node.layoutMode;
    if (typeof node.itemSpacing === "number") out.itemSpacing = node.itemSpacing;
    if (typeof node.paddingTop === "number") out.paddingTop = node.paddingTop;
    if (typeof node.paddingRight === "number") out.paddingRight = node.paddingRight;
    if (typeof node.paddingBottom === "number") out.paddingBottom = node.paddingBottom;
    if (typeof node.paddingLeft === "number") out.paddingLeft = node.paddingLeft;
    if (node.primaryAxisAlignItems) out.primaryAxisAlignItems = node.primaryAxisAlignItems;
    if (node.counterAxisAlignItems) out.counterAxisAlignItems = node.counterAxisAlignItems;
  }

  if (typeof node.cornerRadius === "number" && node.cornerRadius > 0) {
    out.cornerRadius = node.cornerRadius;
  }
  if (typeof node.opacity === "number" && node.opacity < 1) {
    out.opacity = round(node.opacity);
  }

  if (Array.isArray(node.fills) && node.fills.length > 0) {
    const visibleFills = node.fills
      .filter((f: any) => f && f.visible !== false)
      .map(simplifyPaint);
    if (visibleFills.length > 0) out.fills = visibleFills;
  }

  if (Array.isArray(node.strokes) && node.strokes.length > 0) {
    const visibleStrokes = node.strokes
      .filter((s: any) => s && s.visible !== false)
      .map(simplifyPaint);
    if (visibleStrokes.length > 0) {
      out.strokes = visibleStrokes;
      if (typeof node.strokeWeight === "number") out.strokeWeight = node.strokeWeight;
    }
  }

  if (typeof node.characters === "string") {
    out.characters = node.characters;
    if (typeof node.fontSize === "number") out.fontSize = node.fontSize;
    if (node.fontName && typeof node.fontName === "object" && "family" in node.fontName) {
      out.fontName = { family: node.fontName.family, style: node.fontName.style };
    }
  }

  if (Array.isArray(node.children) && node.children.length > 0) {
    if (depth < maxDepth) {
      out.children = node.children.map((child: any) => serializeNode(child, maxDepth, depth + 1));
    } else {
      out.childCount = node.children.length;
    }
  }

  return out;
}

export function serializeWithByteCap(
  node: any,
  maxDepth = 3,
  maxBytes = DEFAULT_MAX_BYTES,
): SerializedResult {
  const full = serializeNode(node, maxDepth);
  if (jsonLength(full) <= maxBytes) {
    return { tree: full, truncated: false };
  }

  // Try reducing depth progressively before slicing children.
  for (let d = maxDepth - 1; d >= 0; d--) {
    const shallower = serializeNode(node, d);
    if (jsonLength(shallower) <= maxBytes) {
      return {
        tree: shallower,
        truncated: true,
        hint: `Response exceeded ${maxBytes} bytes at depth ${maxDepth}; reduced to depth ${d}. Pass node_id to inspect a subtree.`,
      };
    }
  }

  // Even depth 0 or 1 may have too many direct children; trim children list to fit.
  const copy: Record<string, any> = { ...full };
  if (Array.isArray(copy.children)) {
    const total = copy.children.length;
    const kept: any[] = [];
    for (const child of copy.children) {
      const candidate = { ...copy, children: [...kept, child], childCount: total, truncatedChildren: total - kept.length - 1 };
      if (jsonLength(candidate) > maxBytes) break;
      kept.push(child);
    }
    copy.children = kept;
    copy.childCount = total;
    copy.truncatedChildren = total - kept.length;
  }

  // Hard fallback if a single node's own properties exceed maxBytes.
  while (jsonLength(copy) > maxBytes && Array.isArray(copy.children) && copy.children.length > 0) {
    copy.children.pop();
    copy.truncatedChildren = (copy.childCount ?? 0) - copy.children.length;
  }

  return {
    tree: copy,
    truncated: true,
    hint: `Response exceeded ${maxBytes} bytes and was truncated. Pass a specific node_id or smaller depth to inspect details.`,
  };
}

function simplifyPaint(p: any): Record<string, any> {
  if (p.type === "SOLID" && p.color) {
    return {
      type: "SOLID",
      color: rgbToHex(p.color.r, p.color.g, p.color.b),
      ...(typeof p.opacity === "number" && p.opacity < 1 ? { opacity: round(p.opacity) } : {}),
    };
  }
  return { type: p.type };
}

function rgbToHex(r: number, g: number, b: number): string {
  const toHex = (v: number) => Math.max(0, Math.min(255, Math.round(v * 255))).toString(16).padStart(2, "0");
  return `#${toHex(r)}${toHex(g)}${toHex(b)}`.toUpperCase();
}

function round(n: number): number {
  return Math.round(n * 100) / 100;
}

function jsonLength(obj: unknown): number {
  return JSON.stringify(obj).length;
}
