// LADO fork (#114): the title of a LADO dialog. The settings dialog title sits on
// the heading itself, so no LADO dialog restyles the shared DialogTitle
// (docs/LJY-PRD/upstream-sync.ko.md, upstream v0.16.3's blocking design lint).
import type { ReactNode } from "react";
import { DialogTitle } from "../ui/dialog";

export function LadoDialogTitle({ children }: { children: ReactNode }) {
	return (
		<DialogTitle asChild>
			<h2 className="settings-dialog-title text-base">{children}</h2>
		</DialogTitle>
	);
}
