import type { ExtensionAPI } from "@earendil-works/pi-coding-agent";
import { ensureCodegraph } from "./ensure-core.ts";

export default function codegraphEnsure(pi: ExtensionAPI) {
  pi.on("session_start", async (_event, ctx) => {
    await ensureCodegraph({
      cwd: ctx.cwd,
      env: process.env,
      notify: ctx.hasUI ? (message, level) => ctx.ui.notify(message, level) : undefined,
    });
  });
}
