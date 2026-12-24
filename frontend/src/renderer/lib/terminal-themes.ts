import type { ITheme } from "@xterm/xterm";

/** Read a CSS custom property from :root (tokens.css). */
function cssVar(name: string): string {
	if (typeof document === "undefined") return "";
	return getComputedStyle(document.documentElement).getPropertyValue(name).trim();
}

/** xterm palettes harmonized to tokens.css (--color-term-* / semantic colors). */
export function buildTerminalThemes(translucent = false): { dark: ITheme; light: ITheme } {
	const namedThemeActive = typeof document !== "undefined" && Boolean(document.documentElement.dataset.styleTheme);
	// Opaque dark Interface v2 paints the centre panel, where terminals sit, a
	// step darker than the frame (styles.css, --ao-opaque-center); the terminal
	// takes that plate. Elsewhere it is the palette's or the default plate.
	const terminalBg = cssVar("--ao-opaque-center") || (namedThemeActive
		? cssVar("--background")
		: cssVar("--color-bg-terminal-opaque") || cssVar("--color-bg-terminal"));
	const terminalForeground = namedThemeActive ? cssVar("--foreground") : cssVar("--color-text-terminal");
	const terminalCursor = namedThemeActive ? cssVar("--color-term-cursor") : cssVar("--color-working");
	// LADO fork: a named theme's token that repeats its page colour stands for the plate,
	// which opaque dark Interface v2 moves off the page colour.
	const ownOrPlate = (name: string) => {
		const value = namedThemeActive ? cssVar(name) : "";
		return value && value !== cssVar("--background") ? value : terminalBg;
	};
	const terminalCursorText = ownOrPlate("--color-term-cursor-text");
	// Only the canvas becomes transparent; text colors and the block cursor's
	// contrasting glyph color still need the solid theme background.
	// Collapse ANSI black into the plate. Agent TUIs (Cursor's prompt bar) fill
	// rows with "black"; leaving the slot as a true dark color paints a black
	// stripe on the light canvas. Same approach as packages/mobile/lib/theme.ts.
	// A named theme that mirrors a native terminal's palette keeps its own black.
	const ansiBlack = ownOrPlate("--color-term-black");
	const dark: ITheme = {
		background: translucent ? "#00000000" : terminalBg,
		// AO owns the scrollbar gutter; xterm 6 otherwise paints a white ruler edge.
		overviewRulerBorder: "transparent",
		foreground: terminalForeground,
		cursor: terminalCursor,
		cursorAccent: terminalCursorText,
		selectionBackground: cssVar("--color-term-selection-dark"),
		selectionInactiveBackground: cssVar("--color-term-selection-inactive"),
		black: ansiBlack,
		red: cssVar("--color-term-red"),
		green: cssVar("--color-term-green"),
		yellow: cssVar("--color-term-yellow"),
		blue: cssVar("--color-term-blue"),
		magenta: cssVar("--color-term-magenta"),
		cyan: cssVar("--color-term-cyan"),
		white: cssVar("--color-term-white"),
		brightBlack: cssVar("--color-term-bright-black"),
		brightRed: cssVar("--color-term-bright-red"),
		brightGreen: cssVar("--color-term-bright-green"),
		brightYellow: cssVar("--color-term-bright-yellow"),
		brightBlue: cssVar("--color-term-bright-blue"),
		brightMagenta: cssVar("--color-term-bright-magenta"),
		brightCyan: cssVar("--color-term-bright-cyan"),
		brightWhite: cssVar("--color-term-bright-white"),
	};

	const light: ITheme = {
		background: translucent ? "#00000000" : terminalBg,
		// AO owns the scrollbar gutter; xterm 6 otherwise paints a white ruler edge.
		overviewRulerBorder: "transparent",
		foreground: terminalForeground,
		// xterm block cursor fills with `cursor` and paints cell text in
		// `cursorAccent`. --color-working is fine on dark plates but reads as a
		// low-contrast wash on the light terminal bg (#f5f5f4), especially while
		// blinking. Use the terminal foreground so the block stays visible.
		cursor: namedThemeActive ? terminalCursor : terminalForeground,
		cursorAccent: terminalCursorText,
		selectionBackground: cssVar("--color-term-selection-light"),
		selectionInactiveBackground: cssVar("--color-term-selection-inactive-light"),
		black: ansiBlack,
		red: cssVar("--color-term-red"),
		green: cssVar("--color-term-green"),
		yellow: cssVar("--color-term-yellow"),
		blue: cssVar("--color-term-blue"),
		magenta: cssVar("--color-term-magenta"),
		cyan: cssVar("--color-term-cyan"),
		white: cssVar("--color-term-white"),
		brightBlack: cssVar("--color-term-bright-black"),
		brightRed: cssVar("--color-term-bright-red"),
		brightGreen: cssVar("--color-term-bright-green"),
		brightYellow: cssVar("--color-term-bright-yellow"),
		brightBlue: cssVar("--color-term-bright-blue"),
		brightMagenta: cssVar("--color-term-bright-magenta"),
		brightCyan: cssVar("--color-term-bright-cyan"),
		brightWhite: cssVar("--color-term-bright-white"),
	};

	return { dark, light };
}
