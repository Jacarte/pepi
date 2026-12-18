/**
 * Push/Pop Extension
 *
 * Remembers points in the session tree and jumps back to the most recent one.
 *
 *   /push [label]   Mark the current leaf so /pop can return to it
 *   /pop            Navigate to the top mark and remove it from the stack
 *
 * Marks are persisted as custom entries, so the stack survives restarts and
 * /resume. It is rebuilt by replaying every session entry in file order (not
 * the current branch), so marks pushed on an abandoned branch survive a pop.
 *
 * Caveat: if a mark is a user message, navigating to it lands on its parent.
 */

import type { ExtensionAPI, ExtensionContext } from "@earendil-works/pi-coding-agent";

const ENTRY_TYPE = "push-pop";
const STATUS_ID = "push-pop";

export type Mark = { markId: string; label?: string };

type PushPopData = { op: "push"; markId: string; label?: string } | { op: "pop"; markId: string };

type EntryLike = { type?: string; customType?: string; data?: unknown };

/** Rebuilds the mark stack from session entries in file order. */
export function replay(entries: ReadonlyArray<EntryLike>): Mark[] {
	const stack: Mark[] = [];
	for (const entry of entries) {
		if (entry.type !== "custom" || entry.customType !== ENTRY_TYPE) continue;
		const data = entry.data as PushPopData | undefined;
		if (data?.op === "push") stack.push({ markId: data.markId, label: data.label });
		else if (data?.op === "pop") stack.pop();
	}
	return stack;
}

export default function (pi: ExtensionAPI) {
	let stack: Mark[] = [];

	function updateStatus(ctx: ExtensionContext): void {
		const top = stack.at(-1);
		ctx.ui.setStatus(STATUS_ID, top ? `⎇ ${stack.length} · ${top.label ?? top.markId.slice(0, 8)}` : undefined);
	}

	function refresh(ctx: ExtensionContext): void {
		stack = replay(ctx.sessionManager.getEntries());
		updateStatus(ctx);
	}

	pi.on("session_start", (_event, ctx) => refresh(ctx));
	pi.on("session_tree", (_event, ctx) => refresh(ctx));

	pi.registerCommand("push", {
		description: "Mark the current point in the session tree",
		handler: async (args, ctx) => {
			await ctx.waitForIdle();
			// Read the leaf before appending: appending moves the leaf.
			const markId = ctx.sessionManager.getLeafId();
			if (!markId) {
				ctx.ui.notify("push: no point in the session to mark", "warning");
				return;
			}
			const label = args.trim() || undefined;
			const data: PushPopData = { op: "push", markId, label };
			pi.appendEntry(ENTRY_TYPE, data);
			refresh(ctx);
		},
	});

	pi.registerCommand("pop", {
		description: "Navigate to the most recent push mark and remove it",
		handler: async (_args, ctx) => {
			await ctx.waitForIdle();

			const top = stack.at(-1);
			if (!top) {
				ctx.ui.notify("pop: nothing to pop", "info");
				return;
			}

			if (!ctx.sessionManager.getEntry(top.markId)) {
				const data: PushPopData = { op: "pop", markId: top.markId };
				pi.appendEntry(ENTRY_TYPE, data);
				refresh(ctx);
				ctx.ui.notify(`pop: mark ${top.markId.slice(0, 8)} no longer exists; dropped`, "warning");
				return;
			}

			try {
				const result = await ctx.navigateTree(top.markId);
				if (result.cancelled) {
					ctx.ui.notify("pop: navigation cancelled", "info");
					return;
				}
			} catch (error) {
				ctx.ui.notify(`pop: ${error instanceof Error ? error.message : String(error)}`, "error");
				return;
			}

			const data: PushPopData = { op: "pop", markId: top.markId };
			pi.appendEntry(ENTRY_TYPE, data);
			refresh(ctx);
		},
	});
}
