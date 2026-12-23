import { test } from "node:test";
import assert from "node:assert/strict";
import { executeScript, hexToRgb } from "../src/execute.ts";

function createMockFigma(availableFonts: string[] = ["Inter", "PingFang SC"]) {
  const children: any[] = [];
  const loadedFonts: string[] = [];
  let seq = 1;

  const makeNode = (type: string) => {
    const node: any = {
      id: `10:${seq++}`,
      type,
      name: type,
      x: 0,
      y: 0,
      width: 100,
      height: 100,
      visible: true,
      fills: [],
      children: [],
      removed: false,
      resize(w: number, h: number) {
        this.width = w;
        this.height = h;
      },
      appendChild(c: any) {
        this.children.push(c);
      },
      remove() {
        this.removed = true;
        const idx = children.indexOf(this);
        if (idx >= 0) children.splice(idx, 1);
      },
    };
    children.push(node);
    return node;
  };

  const figma = {
    currentPage: {
      id: "0:1",
      name: "Page 1",
      children,
      appendChild(c: any) {
        if (!children.includes(c)) children.push(c);
      },
    },
    createFrame: () => makeNode("FRAME"),
    createText: () => makeNode("TEXT"),
    createRectangle: () => makeNode("RECTANGLE"),
    async loadFontAsync(font: { family: string; style: string }) {
      if (!availableFonts.includes(font.family)) {
        throw new Error(`Font not found: ${font.family}`);
      }
      loadedFonts.push(`${font.family}:${font.style}`);
    },
  };

  return { figma, children, loadedFonts };
}

test("hexToRgb converts hex colors to normalized Figma RGB", () => {
  const rgb = hexToRgb("#FF8000");
  assert.equal(rgb.r, 1);
  assert.ok(Math.abs(rgb.g - 128 / 255) < 0.001);
  assert.equal(rgb.b, 0);
});

test("executeScript creates nodes with helpers and caches fonts", async () => {
  const { figma, loadedFonts } = createMockFigma();
  const fontCache = new Set<string>();

  const res = await executeScript(
    figma as any,
    `
      const frame = await helpers.createFrame({ name: "Login", width: 390, height: 844, fill: "#FFFFFF" });
      helpers.applyAutoLayout(frame, { direction: "VERTICAL", padding: 24, gap: 16 });
      const title = await helpers.createText({ text: "Sign In", fontSize: 28, fontFamily: "Inter" });
      const subtitle = await helpers.createText({ text: "Welcome back", fontSize: 16, fontFamily: "Inter" });
      frame.appendChild(title);
      frame.appendChild(subtitle);
      return { screen: frame.name };
    `,
    fontCache,
  );

  assert.equal(res.ok, true);
  assert.deepEqual(res.result, { screen: "Login" });
  assert.ok(res.created.length >= 1);
  // Font should only be loaded once thanks to cache.
  assert.equal(loadedFonts.filter((f) => f === "Inter:Regular").length, 1);
});

test("executeScript falls back missing font to Inter or PingFang SC with warning", async () => {
  const { figma } = createMockFigma(["Inter", "PingFang SC"]);
  const res = await executeScript(
    figma as any,
    `
      await helpers.ensureFonts(["NonExistentFontXYZ"]);
      return "ok";
    `,
    new Set<string>(),
  );

  assert.equal(res.ok, true);
  assert.ok(res.warnings.some((w) => w.includes("NonExistentFontXYZ")));
});

test("executeScript rolls back newly created nodes on thrown error", async () => {
  const { figma, children } = createMockFigma();

  const res = await executeScript(
    figma as any,
    `
      await helpers.createFrame({ name: "HalfBuilt", width: 390, height: 844 });
      throw new Error("boom inside script");
    `,
    new Set<string>(),
  );

  assert.equal(res.ok, false);
  assert.equal(res.error?.code, "SCRIPT_ERROR");
  assert.ok(res.error?.message.includes("boom inside script"));
  assert.equal(res.rolled_back_count, 1);
  assert.equal(children.length, 0);
  assert.equal(res.rollback?.status, "complete");
  assert.equal(res.rollback?.removed_nodes, 1);
  assert.deepEqual(res.rollback?.failed_node_ids, []);
  assert.ok(typeof res.next_action === "string" && res.next_action.length > 0);
});

test("executeScript syntax error returns zero-write structured error before execution", async () => {
  const { figma, children } = createMockFigma();
  const res = await executeScript(
    figma as any,
    `const broken = ;`,
    new Set<string>(),
  );
  assert.equal(res.ok, false);
  assert.equal(res.error?.code, "SCRIPT_ERROR");
  assert.equal(children.length, 0);
  assert.equal(res.rollback?.status, "complete");
  assert.equal(res.rollback?.removed_nodes, 0);
  assert.equal(res.rollback?.untracked_mutation_warning, false);
  assert.ok(res.next_action?.toLowerCase().includes("syntax"));
});

test("executeScript rolls back newly created nodes in LIFO order and collects partial failures", async () => {
  const { figma } = createMockFigma();
  const removalOrder: string[] = [];

  const origCreateFrame = figma.createFrame;
  figma.createFrame = () => {
    const node = origCreateFrame();
    const origRemove = node.remove.bind(node);
    node.remove = () => {
      removalOrder.push(node.name);
      if (node.name === "Middle") {
        throw new Error("cannot remove middle");
      }
      origRemove();
    };
    return node;
  };

  const res = await executeScript(
    figma as any,
    `
      await helpers.createFrame({ name: "First" });
      await helpers.createFrame({ name: "Middle" });
      await helpers.createFrame({ name: "Last" });
      throw new Error("abort");
    `,
    new Set<string>(),
  );

  assert.equal(res.ok, false);
  assert.deepEqual(removalOrder, ["Last", "Middle", "First"]);
  assert.equal(res.rollback?.status, "partial");
  assert.equal(res.rollback?.removed_nodes, 2);
  assert.equal(res.rollback?.failed_node_ids.length, 1);
  assert.equal(res.rolled_back_count, 2);
  assert.ok(res.next_action?.toLowerCase().includes("partial") || res.next_action?.includes("figma_delete_nodes"));
});

test("executeScript restores existing node properties via helpers.snapshot in LIFO order on error", async () => {
  const { figma } = createMockFigma();
  const existing: any = {
    id: "99:1",
    name: "Original",
    type: "TEXT",
    x: 10,
    y: 20,
    width: 120,
    height: 30,
    visible: true,
    characters: "Hello",
    fills: [{ type: "SOLID", color: { r: 0, g: 0, b: 0 } }],
    resize(w: number, h: number) {
      this.width = w;
      this.height = h;
    },
  };
  figma.currentPage.children.push(existing);
  (figma as any).existing = existing;

  const res = await executeScript(
    figma as any,
    `
      const target = figma.existing;
      helpers.snapshot(target);
      target.name = "Mutated Once";
      target.x = 500;
      helpers.snapshot(target);
      target.name = "Mutated Twice";
      target.characters = "Broken";
      target.visible = false;
      target.resize(999, 999);
      throw new Error("fail after mutation");
    `,
    new Set<string>(),
  );

  assert.equal(res.ok, false);
  assert.ok(res.error?.message.includes("fail after mutation"), `expected script error after mutation, got: ${res.error?.message}`);
  assert.equal(existing.name, "Original");
  assert.equal(existing.x, 10);
  assert.equal(existing.characters, "Hello");
  assert.equal(existing.visible, true);
  assert.equal(existing.width, 120);
  assert.equal(existing.height, 30);
});

