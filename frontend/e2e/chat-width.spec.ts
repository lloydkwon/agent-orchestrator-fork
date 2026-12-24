import { expect, test, type Locator, type Page } from "@playwright/test";

// LADO fork (#73): Chat's conversation and composers cap at one readable width
// (`--chat-column-max-width`, 64rem) and the user's bubble at
// `--chat-human-bubble-max-width`. Measured as painted, since both come from CSS
// variables a DOM test cannot resolve.

const COLUMN_PX = 1024;
const BUBBLE_PX = 744;
const BUBBLE_SHARE = 0.78;
/** A new conversation keeps its narrower centred composer (`max-w-2xl`). */
const EMPTY_COMPOSER_PX = 672;

const width = (target: Locator) => target.evaluate((element) => element.getBoundingClientRect().width);

/** The width a percentage max-width resolves against: the content box of the nearest parent that has a box (`display: contents` has none). */
const parentContentWidth = (target: Locator) => target.evaluate((element) => {
	let parent = element.parentElement!;
	while (getComputedStyle(parent).display === "contents") parent = parent.parentElement!;
	const style = getComputedStyle(parent);
	return parent.clientWidth - Number.parseFloat(style.paddingLeft) - Number.parseFloat(style.paddingRight);
});

async function open(page: Page, view: string, viewportWidth: number) {
	await page.setViewportSize({ width: viewportWidth, height: 1000 });
	await page.goto(`/e2e/chat-width/harness.html?view=${view}`);
	await page.mouse.move(0, 0);
}

const column = (page: Page) => page.getByRole("log", { name: "Conversation" }).locator(":scope > div.mx-auto");
const dock = (page: Page) => page.locator(".cursor-chat-composer-dock > div").first();
const composer = (page: Page) =>
	page.locator("form", { has: page.getByRole("combobox", { name: "Message the agent" }) }).locator("xpath=..");
const bubble = (page: Page) => page.locator(".cursor-chat-human-message").first();

test("@P0 chat column, composer and bubble widen to their caps in a wide window", async ({ page }, testInfo) => {
	await open(page, "chat", 1600);
	await expect(page.getByText("The conversation, its composer dock", { exact: false })).toBeVisible();

	const proof = testInfo.outputPath("chat-width-1600px.png");
	await page.screenshot({ path: proof });
	await testInfo.attach("chat width 1600px", { path: proof, contentType: "image/png" });

	await expect.poll(() => width(column(page)), { message: "conversation column" }).toBe(COLUMN_PX);
	await expect.poll(() => width(dock(page)), { message: "composer dock" }).toBe(COLUMN_PX);
	await expect.poll(() => width(composer(page)), { message: "composer" }).toBe(COLUMN_PX);
	await expect.poll(() => width(bubble(page)), { message: "human bubble" }).toBe(BUBBLE_PX);
});

test("@P0 chat column fits a window narrower than its cap", async ({ page }) => {
	await open(page, "chat", 900);
	await expect(page.getByText("The conversation, its composer dock", { exact: false })).toBeVisible();

	const room = await parentContentWidth(column(page));
	expect(room).toBeLessThan(COLUMN_PX);
	await expect.poll(() => width(column(page)), { message: "conversation column" }).toBe(room);
	await expect.poll(() => width(dock(page)), { message: "composer dock" }).toBe(await parentContentWidth(dock(page)));
	// Below the cap the bubble takes its share of the row, past the old 560px cap.
	const row = await parentContentWidth(bubble(page));
	const painted = await width(bubble(page));
	expect(Math.abs(painted - row * BUBBLE_SHARE)).toBeLessThanOrEqual(1);
	expect(painted).toBeGreaterThan(560);
});

test("@P0 a new conversation keeps its narrower composer", async ({ page }) => {
	await open(page, "empty", 1600);
	await expect(page.getByRole("combobox", { name: "Message the agent" })).toBeVisible();
	await expect(dock(page)).toHaveAttribute("data-empty", "true");
	await expect.poll(() => width(dock(page)), { message: "empty composer dock" }).toBe(EMPTY_COMPOSER_PX);
});

test("@P0 side chat and subagent composers share the chat column cap", async ({ page }) => {
	await open(page, "side", 1600);
	const side = page.locator("form.cursor-chat-composer");
	await expect(side).toBeVisible();
	await expect.poll(() => width(side), { message: "side composer" }).toBe(COLUMN_PX);
	await expect.poll(() => width(side.locator("xpath=..")), { message: "side composer dock" }).toBe(COLUMN_PX);

	await open(page, "subagent", 1600);
	const readOnly = page.getByTestId("subagent-read-only-composer");
	await expect(readOnly).toBeVisible();
	await expect.poll(() => width(readOnly), { message: "subagent composer" }).toBe(COLUMN_PX);
});
