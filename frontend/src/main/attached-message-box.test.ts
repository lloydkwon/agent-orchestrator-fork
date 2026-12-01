import type { BaseWindow, Dialog, MessageBoxOptions } from "electron";
import { describe, expect, it, vi } from "vitest";
import { showAttachedMessageBox } from "./attached-message-box";

const OPTIONS: MessageBoxOptions = { type: "question", message: "Approve?", buttons: ["Cancel", "Approve"], defaultId: 0, cancelId: 0 };

function setup({ destroyed = false } = {}) {
	const order: string[] = [];
	const dialog = {
		showMessageBox: vi.fn(async (..._args: unknown[]) => {
			order.push("shown");
			return { response: 1, checkboxChecked: false };
		}),
	};
	const parent = {
		isDestroyed: () => destroyed,
		setEnabled: vi.fn((enabled: boolean) => order.push(`enabled:${enabled}`)),
	};
	return {
		dialog: dialog as unknown as Pick<Dialog, "showMessageBox"> & typeof dialog,
		parent: parent as unknown as BaseWindow & typeof parent,
		order,
	};
}

describe("showAttachedMessageBox", () => {
	it("enables the parent again on Linux once the box is up, so a held mouse button cannot keep the pointer grabbed", async () => {
		const { dialog, parent, order } = setup();

		await expect(showAttachedMessageBox(dialog, parent, OPTIONS, "linux")).resolves.toEqual({ response: 1, checkboxChecked: false });

		expect(dialog.showMessageBox).toHaveBeenCalledWith(parent, OPTIONS);
		expect(order).toEqual(["shown", "enabled:true"]);
	});

	it.each(["darwin", "win32"] as const)("leaves the parent disabled while the box is up on %s", async (platform) => {
		const { dialog, parent } = setup();

		await showAttachedMessageBox(dialog, parent, OPTIONS, platform);

		expect(dialog.showMessageBox).toHaveBeenCalledWith(parent, OPTIONS);
		expect(parent.setEnabled).not.toHaveBeenCalled();
	});

	it("does not touch a parent that is already gone", async () => {
		const { dialog, parent } = setup({ destroyed: true });

		await showAttachedMessageBox(dialog, parent, OPTIONS, "linux");

		expect(parent.setEnabled).not.toHaveBeenCalled();
	});

	it("shows a free-standing box when there is no parent", async () => {
		const { dialog } = setup();

		await showAttachedMessageBox(dialog, null, OPTIONS, "linux");

		expect(dialog.showMessageBox.mock.lastCall).toEqual([OPTIONS]);
	});
});
