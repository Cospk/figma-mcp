import { serializeWithByteCap } from "./serializer.ts";
import { executeScript, hexToRgb, loadFontWithFallback } from "./execute.ts";

function uint8ToBase64(bytes: Uint8Array): string {
  // Works in both Figma Plugin sandbox and Node.js.
  if (typeof Buffer !== "undefined") {
    return Buffer.from(bytes).toString("base64");
  }
  const chars = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/";
  let result = "";
  let i = 0;
  for (; i < bytes.length - 2; i += 3) {
    result += chars[bytes[i] >> 2];
    result += chars[((bytes[i] & 3) << 4) | (bytes[i + 1] >> 4)];
    result += chars[((bytes[i + 1] & 15) << 2) | (bytes[i + 2] >> 6)];
    result += chars[bytes[i + 2] & 63];
  }
  if (i < bytes.length) {
    result += chars[bytes[i] >> 2];
    if (i === bytes.length - 1) {
      result += chars[(bytes[i] & 3) << 4] + "==";
    } else {
      result += chars[((bytes[i] & 3) << 4) | (bytes[i + 1] >> 4)];
      result += chars[(bytes[i + 1] & 15) << 2] + "=";
    }
  }
  return result;
}

export async function handleCommand(
  figma: any,
  op: string,
  args: Record<string, any> = {},
  fontCache: Set<string>,
): Promise<unknown> {
  switch (op) {
    case "get_context": {
      const depth = typeof args.depth === "number" ? args.depth : 3;
      const target = args.node_id ? await figma.getNodeByIdAsync(args.node_id) : figma.currentPage;
      if (!target) {
        throw new Error(`Node not found: ${args.node_id}`);
      }
      return serializeWithByteCap(target, depth);
    }

    case "get_selection": {
      const depth = typeof args.depth === "number" ? args.depth : 3;
      const selection: any[] = figma.currentPage?.selection ?? [];
      return {
        count: selection.length,
        items: selection.map((node) => serializeWithByteCap(node, depth).tree),
      };
    }

    case "get_tokens": {
      const [paintStyles, textStyles, effectStyles, collections, variables] = await Promise.all([
        figma.getLocalPaintStylesAsync(),
        figma.getLocalTextStylesAsync(),
        figma.getLocalEffectStylesAsync(),
        figma.variables.getLocalVariableCollectionsAsync(),
        figma.variables.getLocalVariablesAsync(),
      ]);
      return {
        paint_styles: paintStyles.map((s: any) => ({ id: s.id, name: s.name })),
        text_styles: textStyles.map((s: any) => ({ id: s.id, name: s.name, fontSize: s.fontSize, fontName: s.fontName })),
        effect_styles: effectStyles.map((s: any) => ({ id: s.id, name: s.name })),
        variable_collections: collections.map((c: any) => ({
          id: c.id,
          name: c.name,
          modes: c.modes,
          variable_count: c.variableIds?.length ?? 0,
        })),
        variables: variables.map((v: any) => ({
          id: v.id,
          name: v.name,
          resolvedType: v.resolvedType,
          collectionId: v.variableCollectionId,
        })),
      };
    }

    case "screenshot": {
      const scale = typeof args.scale === "number" ? args.scale : 2;
      const target = args.node_id ? await figma.getNodeByIdAsync(args.node_id) : figma.currentPage;
      if (!target) {
        throw new Error(`Node not found: ${args.node_id}`);
      }
      const bytes: Uint8Array = await target.exportAsync({
        format: "PNG",
        constraint: { type: "SCALE", value: scale },
      });
      return {
        node_id: target.id,
        mime_type: "image/png",
        base64: uint8ToBase64(bytes),
      };
    }

    case "execute": {
      const code = String(args.code ?? "").trim();
      if (!code) {
        throw new Error("code is required");
      }
      const res = await executeScript(figma, code, fontCache);
      if (!res.ok) {
        const err = new Error(res.error?.message ?? "script execution failed");
        (err as any).code = res.error?.code ?? "SCRIPT_ERROR";
        (err as any).hint = res.next_action ?? res.error?.hint;
        (err as any).rollback = res.rollback;
        (err as any).next_action = res.next_action;
        throw err;
      }
      return res;
    }

    case "update_nodes": {
      const updates: any[] = Array.isArray(args.updates) ? args.updates : [];
      const updated: string[] = [];
      const missing: string[] = [];
      const warnings: string[] = [];

      for (const u of updates) {
        const node = await figma.getNodeByIdAsync(u.node_id);
        if (!node) {
          missing.push(u.node_id);
          continue;
        }
        if (typeof u.name === "string") node.name = u.name;
        if (typeof u.x === "number") node.x = u.x;
        if (typeof u.y === "number") node.y = u.y;
        if (typeof u.visible === "boolean") node.visible = u.visible;
        if (typeof u.cornerRadius === "number") node.cornerRadius = u.cornerRadius;
        if (typeof u.fill === "string") {
          node.fills = [{ type: "SOLID", color: hexToRgb(u.fill) }];
        }
        if ((typeof u.width === "number" || typeof u.height === "number") && typeof node.resize === "function") {
          node.resize(u.width ?? node.width, u.height ?? node.height);
        }
        if (typeof u.text === "string" && node.type === "TEXT") {
          const family = node.fontName?.family ?? "Inter";
          const style = node.fontName?.style ?? "Regular";
          await loadFontWithFallback(figma, family, style, fontCache, warnings);
          node.characters = u.text;
        }
        updated.push(node.id);
      }
      return { updated, missing, warnings };
    }

    case "delete_nodes": {
      const ids: string[] = Array.isArray(args.node_ids) ? args.node_ids : [];
      const deleted: string[] = [];
      const missing: string[] = [];
      for (const id of ids) {
        const node = await figma.getNodeByIdAsync(id);
        if (!node) {
          missing.push(id);
          continue;
        }
        node.remove();
        deleted.push(id);
      }
      return { deleted, missing };
    }

    case "export_assets": {
      const ids: string[] = Array.isArray(args.node_ids) ? args.node_ids : [];
      const format = String(args.format ?? "svg").toUpperCase();
      const scale = typeof args.scale === "number" ? args.scale : 2;
      const assets: Array<{ node_id: string; name: string; format: string; base64: string }> = [];
      for (const id of ids) {
        const node = await figma.getNodeByIdAsync(id);
        if (!node) continue;
        const settings: any = { format };
        if (format === "PNG" || format === "JPG") {
          settings.constraint = { type: "SCALE", value: scale };
        }
        const bytes: Uint8Array = await node.exportAsync(settings);
        assets.push({
          node_id: node.id,
          name: node.name,
          format: format.toLowerCase(),
          base64: uint8ToBase64(bytes),
        });
      }
      return { assets };
    }

    default:
      throw new Error(`Unknown command op: ${op}`);
  }
}
