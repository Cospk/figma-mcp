import { test } from "node:test";
import assert from "node:assert/strict";
import { serializeNode, serializeWithByteCap } from "../src/serializer.ts";

test("serializeNode keeps core layout/style/text fields and respects depth", () => {
  const tree = {
    id: "1:1",
    name: "Home Screen",
    type: "FRAME",
    x: 0,
    y: 0,
    width: 390,
    height: 844,
    visible: true,
    layoutMode: "VERTICAL",
    paddingTop: 16,
    paddingRight: 16,
    paddingBottom: 16,
    paddingLeft: 16,
    itemSpacing: 12,
    cornerRadius: 24,
    fills: [{ type: "SOLID", color: { r: 1, g: 1, b: 1 }, visible: true }],
    pluginDataNoisy: "should be stripped",
    children: [
      {
        id: "1:2",
        name: "Title",
        type: "TEXT",
        x: 16,
        y: 16,
        width: 200,
        height: 28,
        visible: true,
        characters: "Welcome",
        fontSize: 22,
        children: [
          { id: "1:3", name: "Too Deep", type: "RECTANGLE", x: 0, y: 0, width: 10, height: 10, visible: true },
        ],
      },
    ],
  };

  const out = serializeNode(tree as any, 1) as any;
  assert.equal(out.id, "1:1");
  assert.equal(out.name, "Home Screen");
  assert.equal(out.layoutMode, "VERTICAL");
  assert.equal(out.itemSpacing, 12);
  assert.equal(out.cornerRadius, 24);
  assert.equal(out.pluginDataNoisy, undefined);
  assert.equal(out.children.length, 1);
  assert.equal(out.children[0].characters, "Welcome");
  assert.equal(out.children[0].children, undefined);
  assert.equal(out.children[0].childCount, 1);
});

test("serializeWithByteCap truncates oversized trees with flag and hint", () => {
  const bigChildren = Array.from({ length: 400 }, (_, i) => ({
    id: `2:${i}`,
    name: `Card_${i}_${"X".repeat(120)}`,
    type: "FRAME",
    x: 0,
    y: i * 10,
    width: 300,
    height: 80,
    visible: true,
    characters: "Sample content ".repeat(10),
  }));

  const root = {
    id: "2:0",
    name: "Giant Page",
    type: "PAGE",
    children: bigChildren,
  };

  const result = serializeWithByteCap(root as any, 3, 4096);
  assert.equal(result.truncated, true);
  assert.ok(result.hint && result.hint.length > 0);
  assert.ok(JSON.stringify(result.tree).length <= 4096);
});
