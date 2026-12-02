import { expect, test, type Locator, type Page } from "@playwright/test";

// LADO fork (#69): Chat reads in the terminal's face, and its text and composer
// follow the saved Chat size (`ao.chat.fontSize`). Measured as painted, since
// the face comes from CSS variables a DOM test cannot resolve.

async function face(page: Page, variable: string) {
	return page.evaluate((variable) => {
		const probe = document.createElement("span");
		probe.style.fontFamily = `var(${variable})`;
		document.body.append(probe);
		const family = getComputedStyle(probe).fontFamily;
		probe.remove();
		return family;
	}, variable);
}

const paint = (target: Locator) => target.evaluate((element) => {
	const style = getComputedStyle(element);
	return { family: style.fontFamily, size: style.fontSize };
});

for (const theme of ["dark", "light"] as const) {
	for (const size of [14, 18]) {
		test(`@P0 chat text uses the terminal face at ${size}px: ${theme}`, async ({ page }, testInfo) => {
			await page.setViewportSize({ width: 1100, height: 850 });
			await page.goto(`/e2e/chat-font/harness.html?theme=${theme}${size === 14 ? "" : `&size=${size}`}`);
			const answer = page.getByText("The fallback now waits for", { exact: false });
			await expect(answer).toBeVisible();

			const terminal = await face(page, "--font-terminal");
			const app = await face(page, "--font-family-base");
			expect(terminal).toMatch(/^"Cascadia Code"/);
			expect(app).not.toBe(terminal);

			const code = size - 2;
			const timeline = page.locator(".cursor-chat-timeline");
			const expected: [string, Locator, number][] = [
				["agent prose", answer, size],
				["inline code", timeline.locator("p code").first(), code],
				["code block", timeline.locator("pre code").first(), code],
				["human message", timeline.getByText("캔버스 렌더러가 실패할 때"), size],
				["composer", page.getByRole("combobox", { name: "Message the agent" }), size],
			];
			for (const [name, target, px] of expected) {
				expect(await paint(target), name).toEqual({ family: terminal, size: `${px}px` });
			}
			const worked = timeline.getByRole("button", { name: /^Worked for/ });
			expect((await paint(worked)).family, "activity summary").toBe(terminal);
			await worked.click();
			expect((await paint(timeline.getByRole("button", { name: "Viewed changes" }))).family, "activity row").toBe(terminal);
			expect((await paint(page.locator(".chat-composer-text").filter({ hasText: /\S/ }).first())).family, "composer placeholder").toBe(terminal);
			// The header tabs keep the app's face.
			expect((await paint(page.getByRole("tab", { name: /Restore Canvas Renderer Fallback/ }))).family, "header tab").toBe(app);

			await page.mouse.move(0, 0);
			const proof = testInfo.outputPath(`chat-font-${theme}-${size}px.png`);
			await page.screenshot({ path: proof });
			await testInfo.attach(`chat font ${theme} ${size}px`, { path: proof, contentType: "image/png" });
		});
	}
}
