import { handleCommand } from "./handlers.ts";
import { PROTOCOL_VERSION, type PluginRequest, type PluginResponse } from "./types.ts";

declare const figma: any;
declare const __html__: string;

const fontCache = new Set<string>();

// Keep a hidden UI iframe alive solely to host the WebSocket bridge (main sandbox lacks WebSocket).
figma.showUI(__html__, { visible: false });

function sendHello() {
  figma.ui.postMessage({
    type: "hello",
    protocol_version: PROTOCOL_VERSION,
    file_key: figma.fileKey ?? figma.root?.name ?? "default",
    file_name: figma.root?.name ?? "Untitled",
    page_name: figma.currentPage?.name ?? "Page 1",
  });
}

figma.ui.onmessage = async (msg: any) => {
  if (msg?.type === "ui-ready") {
    sendHello();
    return;
  }

  if (msg?.type !== "rpc-request") return;
  const req = msg.payload as PluginRequest;

  try {
    const data = await handleCommand(figma, req.op, req.args ?? {}, fontCache);
    const resp: PluginResponse = {
      id: req.id,
      protocol_version: PROTOCOL_VERSION,
      ok: true,
      data,
    };
    figma.ui.postMessage({ type: "rpc-response", payload: resp });
  } catch (err: any) {
    const resp: PluginResponse = {
      id: req.id,
      protocol_version: PROTOCOL_VERSION,
      ok: false,
      error: {
        code: err?.code ?? "INTERNAL_ERROR",
        message: err instanceof Error ? err.message : String(err),
        hint: err?.hint,
        next_action: err?.next_action,
        rollback: err?.rollback,
      },
    };
    figma.ui.postMessage({ type: "rpc-response", payload: resp });
  }
};
