import type { BaseWindow, Dialog, MessageBoxOptions, MessageBoxReturnValue } from "electron";

/**
 * Shows a message box attached to `parent`, or a free-standing one without it.
 *
 * On Linux (X11) Electron disables the parent's input while an attached box is
 * open. When a mouse button is still down in the parent at that moment (a
 * second click while the box is on its way, a double click), the button
 * release is dropped and Chromium keeps its pointer grab: the box cannot be
 * clicked, and neither can anything else on the screen, until the box is
 * closed from the keyboard. Enabling the parent again as soon as the box is up
 * lets the release through; the box stays attached to and above the parent.
 * Reproduced with Electron 44.7.0 under Xvfb: 4 of 4 runs grabbed without
 * this, 0 of 4 with it.
 */
export function showAttachedMessageBox(
	dialog: Pick<Dialog, "showMessageBox">,
	parent: BaseWindow | null,
	options: MessageBoxOptions,
	platform: NodeJS.Platform = process.platform,
): Promise<MessageBoxReturnValue> {
	if (!parent) return dialog.showMessageBox(options);
	const shown = dialog.showMessageBox(parent, options);
	if (platform === "linux" && !parent.isDestroyed()) parent.setEnabled(true);
	return shown;
}
