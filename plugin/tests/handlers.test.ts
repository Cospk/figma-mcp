import { test } from "node:test";
import assert from "node:assert/strict";
import { handleCommand } from "../src/handlers.ts";

function createFakeFigma() {
  const nodes = new Map<string, any>();
  const textNode: any = {
    id: "1:2",
    name: "Label",
    type: "TEXT",
    x: 10,
    y: 20,
    width: 100,
    height: 30,
    visible: true,
    characters: "Old",
    fills: [],
    fontName: { family: "Inter", style: "Regular" },
    resize(w: number, h: number) {
      this.width = w;
      this.height = h;
    },
    remove() {
      nodes.delete(this.id);
    },
    async exportAsync() {
      return new Uint8Array([0x89, 0x50, 0x4e, 0x47]);
    },
  };
  nodes.set(textNode.id, textNode);

  const page: any = {
    id: "0:1",
    name: "Main",
    type: "PAGE",
    children: [textNode],
    selection: [textNode],
    appendChild(n: any) {
      this.children.push(n);
      nodes.set(n.id, n);
    },
    async exportAsync() {
      return new Uint8Array([0x89, 0x50, 0x4e, 0x47]);
    },
  };

  const figma: any = {
    fileKey: "file_1",
    root: { name: "Demo App" },
    currentPage: page,
    async getNodeByIdAsync(id: string) {
      return nodes.get(id) ?? null;
    },
    async getLocalPaintStylesAsync() {
      return [{ id: "S:1", name: "Primary", paints: [{ type: "SOLID", color: { r: 0, g: 0.5, b: 1 } }] }];
    },
    async getLocalTextStylesAsync() {
      return [];
    },
    async getLocalEffectStylesAsync() {
      return [];
    },
    variables: {
      async getLocalVariableCollectionsAsync() {
        return [{ id: "VC:1", name: "Tokens", modes: [{ modeId: "m1", name: "Light" }], variableIds: [] }];
      },
      async getLocalVariablesAsync() {
        return [];
      },
    },
    async loadFontAsync() {},
    createFrame() {
      const f = { id: "9:9", name: "Frame", type: "FRAME", x: 0, y: 0, width: 100, height: 100, visible: true, fills: [], children: [], resize(w: number, h: number) { this.width = w; this.height = h; }, appendChild(c: any) { this.children.push(c); }, remove() { nodes.delete(this.id); } };
      nodes.set(f.id, f);
      return f;
    },
    createText() {
      return textNode;
    },
  };
  return { figma, nodes, textNode };
}

test("handleCommand rejects unknown op", async () => {
  const { figma } = createFakeFigma();
  await assert.rejects(() => handleCommand(figma, "no_such_op", {}, new Set()));
});

test("handleCommand handles get_context, get_selection, get_tokens, update_nodes, screenshot, delete_nodes", async () => {
  const { figma, textNode, nodes } = createFakeFigma();
  const cache = new Set<string>();

  const ctx = await handleCommand(figma, "get_context", { depth: 2 }, cache) as any;
  assert.equal(ctx.tree.name, "Main");

  const sel = await handleCommand(figma, "get_selection", { depth: 2 }, cache) as any;
  assert.equal(sel.items.length, 1);

  const tokens = await handleCommand(figma, "get_tokens", {}, cache) as any;
  assert.equal(tokens.paint_styles.length, 1);
  assert.equal(tokens.variable_collections.length, 1);

  const upd = await handleCommand(
    figma,
    "update_nodes",
    { updates: [{ node_id: "1:2", text: "New Text", width: 240, height: 40, visible: false }] },
    cache,
  ) as any;
  assert.equal(upd.updated.length, 1);
  assert.equal(textNode.characters, "New Text");
  assert.equal(textNode.width, 240);
  assert.equal(textNode.visible, false);

  const shot = await handleCommand(figma, "screenshot", { node_id: "1:2", scale: 2 }, cache) as any;
  assert.equal(shot.mime_type, "image/png");
  assert.ok(typeof shot.base64 === "string" && shot.base64.length > 0);

  const del = await handleCommand(figma, "delete_nodes", { node_ids: ["1:2"] }, cache) as any;
  assert.deepEqual(del.deleted, ["1:2"]);
  assert.equal(nodes.has("1:2"), false);
});
