// LADO fork (#69): a real ChatWorkspace with production CSS, without the shell
// or daemon, to measure the Chat face and size the way the app paints them.
import { createRoot } from "react-dom/client";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { I18nextProvider } from "react-i18next";
import { appI18n } from "../../src/renderer/i18n";
import { TooltipProvider } from "../../src/renderer/components/ui/tooltip";
import { ChatWorkspace } from "../../src/renderer/components/chat/ChatWorkspace";
import { chatFixtureSettled } from "../../src/renderer/lib/chat-fixture";
import type { ConversationSnapshot } from "../../src/renderer/types/conversation";
import "../../src/renderer/styles.css";

const params = new URLSearchParams(location.search);
document.documentElement.dataset.theme = params.get("theme") === "light" ? "light" : "dark";
// Preload sets the platform in the desktop app; Linux carries the owner's terminal faces.
document.documentElement.dataset.aoPlatform = params.get("platform") ?? "linux";
const size = params.get("size");
if (size) window.localStorage.setItem("ao.chat.fontSize", size);
else window.localStorage.removeItem("ao.chat.fontSize");

const now = "2026-12-02T06:00:00Z";
const answer = [
	"### 바꾼 곳",
	"",
	"The fallback now waits for `canvas.getContext` before it swaps renderers. 터미널과 같은 글꼴로 읽힙니다.",
	"",
	"- `src/renderer/canvas.ts` 의 초기화 순서",
	"- 실패하면 DOM 렌더러로 돌아갑니다",
	"",
	"```ts",
	"const context = canvas.getContext(\"webgl2\");",
	"if (!context) return createDomRenderer(host);",
	"```",
].join("\n");
const snapshot: ConversationSnapshot = {
	...chatFixtureSettled,
	sessionId: "chat-font",
	conversationId: "chat-font-conversation",
	latestSequence: 3,
	turns: [{ id: "turn-1", state: "completed", requestedAt: now, startedAt: now, completedAt: now }],
	items: [
		{ kind: "message", id: "question", sequence: 1, revision: 1, turnId: "turn-1", role: "user", origin: "human", text: "캔버스 렌더러가 실패할 때 무엇을 바꿨는지 알려 줘.", streaming: false, delivery: "accepted", createdAt: now },
		{ kind: "activity", id: "command", sequence: 2, revision: 0, turnId: "turn-1", activityKind: "command", status: "completed", summary: "git diff --stat", detail: { command: "git diff --stat", output: " src/renderer/canvas.ts | 4 ++--\n", exitCode: 0, durationMs: 12 }, createdAt: now },
		{ kind: "message", id: "answer", sequence: 3, revision: 1, turnId: "turn-1", role: "assistant", origin: "provider", text: answer, streaming: false, createdAt: now },
	],
};
const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });

createRoot(document.getElementById("root")!).render(
	<QueryClientProvider client={client}><I18nextProvider i18n={appI18n}><TooltipProvider>
		<main className="app-shell-root flex h-screen flex-col bg-background text-foreground">
			<ChatWorkspace snapshot={snapshot} onSend={async () => {}} />
		</main>
	</TooltipProvider></I18nextProvider></QueryClientProvider>,
);
