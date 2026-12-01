import { expect, test } from "vitest";
import type { LadoTask } from "../../lib/lado";
import fixture from "./lado-lanes.fixture.json";
import { ladoTaskLane, type LadoTaskLane } from "./LadoLanes";

// LADO fork (agent-orchestrator-fork#46): the daemon tells the orchestrator
// what waits for the developer with the board's lanes (domain.LadoTaskLaneAt).
// Its golden test (backend TestLadoLanesFixture) writes each case's task as the
// task list sends it, with the lane the daemon gives it; the board must put the
// task in the same lane, so the two never tell the developer different things.

type FixtureCase = { name: string; lane: LadoTaskLane; task: LadoTask };

const cases = fixture.cases as unknown as FixtureCase[];

test("the fixture covers every lane", () => {
	expect(new Set(cases.map((c) => c.lane))).toEqual(new Set<LadoTaskLane>(["plan", "plan_review", "queued", "board"]));
});

test.each(cases.map((c) => [c.name, c] as const))("%s: the board's lane is the daemon's", (_name, c) => {
	expect(ladoTaskLane(c.task)).toBe(c.lane);
});
