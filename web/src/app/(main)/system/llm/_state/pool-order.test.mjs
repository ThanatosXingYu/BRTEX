import { movePoolMember, poolOrderEntries, setPoolParticipation } from "./pool-order.ts";
import assert from "node:assert/strict";
import test from "node:test";

const member = (id, active = false, excluded = false) => ({
  profile_id: String(id),
  name: `p${id}`,
  model: `m${id}`,
  format: "openai-responses",
  priority: 0,
  active,
  excluded,
  state: "ok",
  fails: 0,
  trips: 0,
  cooldown_secs: 0,
});

test("active stays first while other profiles move one position", () => {
  const chain = [member(1, true), member(2), member(3), member(4)];
  assert.deepEqual(
    movePoolMember(chain, "3", -1).map((m) => m.profile_id),
    ["1", "3", "2", "4"],
  );
  assert.deepEqual(
    movePoolMember(chain, "2", 1).map((m) => m.profile_id),
    ["1", "3", "2", "4"],
  );
  assert.equal(movePoolMember(chain, "1", 1), chain);
  assert.equal(movePoolMember(chain, "2", -1), chain);
  assert.equal(movePoolMember(chain, "4", 1), chain);
});

test("participation toggles for non-active profiles only", () => {
  const chain = [member(1, true), member(2), member(3, false, true)];
  const excluded = setPoolParticipation(chain, "2", false);
  assert.equal(excluded[1].excluded, true);
  assert.equal(setPoolParticipation(excluded, "2", true)[1].excluded, false);
  assert.equal(setPoolParticipation(chain, "1", false), chain);
  assert.equal(setPoolParticipation(chain, "3", true)[2].excluded, false);
});

test("payload writes descending priorities and keeps the active profile included", () => {
  const chain = [member(1, true, true), member(2, false, true), member(3)];
  assert.deepEqual(poolOrderEntries(chain), [
    { id: 1, priority: 3, pool_exclude: false },
    { id: 2, priority: 2, pool_exclude: true },
    { id: 3, priority: 1, pool_exclude: false },
  ]);
});
