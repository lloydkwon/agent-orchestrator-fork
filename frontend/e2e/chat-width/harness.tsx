// LADO fork (#73): the Chat column, its composer, a side chat's composer and a
// subagent's read-only composer with production CSS, without the shell or
// daemon, to measure the widths they paint at a given window size.
import { useState, type ReactNode } from "react";
import { createRoot } from "react-dom/client";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { I18nextProvider } from "react-i18next";
import { appI18n } from "../../src/renderer/i18n";
import { TooltipProvider } from "../../src/renderer/components/ui/tooltip";
import { ChatWorkspace } from "../../src/renderer/components/chat/ChatWorkspace";
import { SideComposer } from "../../src/renderer/components/chat/IndependentSideChats";
import { SubagentPanel } from "../../src/renderer/components/chat/SubagentPanel";
import { emptySideChatDraft } from "../../src/renderer/components/chat/sideChatDraft";
import { chatFixtureSettled } from "../../src/renderer/lib/chat-fixture";
import { subagentHandback, subagentLaunch, subagentMessage } from "../../src/renderer/test/subagent-fixtures";
import type { ConversationSnapshot } from "../../src/renderer/types/conversation";
import "../../src/renderer/styles.css";

const params = new URLSearchParams(location.search);
document.documentElement.dataset.theme = params.get("theme") === "light" ? "light" : "dark";
document.documentElement.dataset.aoPlatform = "linux";
window.localStorage.removeItem("ao.chat.fontSize");

const now = "2026-12-02T06:00:00Z";
const question = [
	"넓은 화면에서 Chat 대화가 가운데 좁은 칸에만 그려져서 코드 블록과 표가 자꾸 접혀.",
	"The conversation column should use more of a wide window, while a narrow window or split pane keeps fitting its width as it does today.",
	"사람 말풍선도 같은 비율로 넓혀 줘.",
].join(" ");
const answer = [
	"### 바꾼 곳",
	"",
	"The conversation, its composer dock and the composer now share one readable width token, so a wide window shows long lines, tables and code blocks without folding them as often.",
	"",
	"| 자리 | 전 | 후 |",
	"| --- | --- | --- |",
	"| 대화 타임라인 | 768px | 1024px |",
	"| 입력 도크·입력창 | 768px | 1024px |",
	"| 사람 말풍선 | min(78%, 560px) | min(78%, 744px) |",
	"",
	"```ts",
	"const column = getComputedStyle(document.documentElement).getPropertyValue(\"--chat-column-max-width\"); // 64rem, one place for every chat surface",
	"```",
].join("\n");
const conversation: ConversationSnapshot = {
	...chatFixtureSettled,
	sessionId: "chat-width",
	conversationId: "chat-width-conversation",
	latestSequence: 2,
	turns: [{ id: "turn-1", state: "completed", requestedAt: now, startedAt: now, completedAt: now }],
	items: [
		{ kind: "message", id: "question", sequence: 1, revision: 1, turnId: "turn-1", role: "user", origin: "human", text: question, streaming: false, delivery: "accepted", createdAt: now },
		{ kind: "message", id: "answer", sequence: 2, revision: 1, turnId: "turn-1", role: "assistant", origin: "provider", text: answer, streaming: false, createdAt: now },
	],
};
const emptyConversation: ConversationSnapshot = {
	...chatFixtureSettled,
	sessionId: "chat-width-empty",
	conversationId: "chat-width-empty-conversation",
	latestSequence: 0,
	turns: [],
	items: [],
};
const noop = () => {};
const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });

function SideSample() {
	const [draft, setDraft] = useState({ ...emptySideChatDraft(), text: "A side-chat question" });
	return <SideComposer draft={draft} onChange={(text) => setDraft({ ...draft, text })}
		onSend={noop} onInterrupt={noop} onAttach={noop} files={[]} onRemoveFile={noop}
		ready running={false} sending={false} models={[]} skills={[]}
		side={{ id: "side", label: "Side chat", sessionId: "chat-width", mainConversationId: "main", contextMode: "fork", state: "ready", hasWork: false, createdAt: now, updatedAt: now }}
		onSettings={noop} onRemoveReference={noop} onRemoveAllReferences={noop} onCompact={noop} focusKey={0} />;
}

const subagent = {
	launch: subagentLaunch("a", "Audit: info pages"),
	steps: [
		subagentMessage("a1", "tool-a", "Looking at the FAQ next."),
		subagentHandback("a2", "tool-a", "The FAQ never mentions shipping."),
	],
	live: true,
};

function View(): ReactNode {
	switch (params.get("view")) {
		case "empty":
			return <ChatWorkspace snapshot={emptyConversation} onSend={async () => {}} />;
		case "side":
			return <div className="flex flex-1 flex-col justify-end"><SideSample /></div>;
		case "subagent":
			return <SubagentPanel subagents={[subagent]} openId="a" onOpen={noop} onBack={noop} harness="claude-code" />;
		default:
			return <ChatWorkspace snapshot={conversation} onSend={async () => {}} />;
	}
}

createRoot(document.getElementById("root")!).render(
	<QueryClientProvider client={client}><I18nextProvider i18n={appI18n}><TooltipProvider>
		<main className="app-shell-root flex h-screen flex-col bg-background text-foreground">
			<View />
		</main>
	</TooltipProvider></I18nextProvider></QueryClientProvider>,
);
