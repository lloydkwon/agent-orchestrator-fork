// @vitest-environment node
import { readFileSync } from "node:fs";
import ts from "typescript";
import { describe, expect, it } from "vitest";

// LADO fork (#69): the Chat tells main only when its engagement changes, so main
// may drop it only when the renderer starts over too. did-start-loading also
// fires when an iframe in the shell loads (a Chat's RenderFrame, a link preview,
// the artifact viewer); clearing there left main thinking the user had left the
// Chat while the caret stayed in its composer.

const source = ts.createSourceFile("main.ts", readFileSync(new URL("../main.ts", import.meta.url), "utf8"), ts.ScriptTarget.Latest, true);

function clearsChatEngagement(handler: ts.Node): boolean {
	let found = false;
	const visit = (node: ts.Node) => {
		if (
			ts.isBinaryExpression(node) &&
			node.operatorToken.kind === ts.SyntaxKind.EqualsToken &&
			ts.isIdentifier(node.left) &&
			node.left.text === "chatFontSizeEngaged" &&
			node.right.kind === ts.SyntaxKind.FalseKeyword
		) found = true;
		ts.forEachChild(node, visit);
	};
	visit(handler);
	return found;
}

function shellEventsClearingChatEngagement(): string[] {
	const events: string[] = [];
	const visit = (node: ts.Node) => {
		if (
			ts.isCallExpression(node) &&
			node.expression.getText(source) === "shellWebContents.on" &&
			ts.isStringLiteral(node.arguments[0]) &&
			node.arguments[1] !== undefined &&
			clearsChatEngagement(node.arguments[1])
		) events.push(node.arguments[0].text);
		ts.forEachChild(node, visit);
	};
	visit(source);
	return events.sort();
}

describe("main's Chat engagement", () => {
	it("is cleared when the shell document is replaced or gone, not when a frame inside it loads", () => {
		const events = shellEventsClearingChatEngagement();
		expect(events).toEqual(["did-navigate", "render-process-gone"]);
	});
});
