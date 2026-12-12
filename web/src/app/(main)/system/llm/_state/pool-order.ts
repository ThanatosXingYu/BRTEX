import type { LLMPoolMember } from "@/lib/types";

export type LLMPoolOrderEntry = {
  id: number;
  priority: number;
  pool_exclude: boolean;
};

export function movePoolMember(chain: LLMPoolMember[], profileId: string, direction: -1 | 1): LLMPoolMember[] {
  const index = chain.findIndex((member) => member.profile_id === profileId);
  const target = index + direction;
  if (index < 0 || chain[index].active || target <= 0 || target >= chain.length) {
    return chain;
  }
  const next = chain.slice();
  [next[index], next[target]] = [next[target], next[index]];
  return next;
}

export function setPoolParticipation(chain: LLMPoolMember[], profileId: string, participate: boolean): LLMPoolMember[] {
  const index = chain.findIndex((member) => member.profile_id === profileId);
  if (index < 0) return chain;
  const member = chain[index];
  if (member.active && !participate) return chain;
  const excluded = !participate;
  if (member.excluded === excluded) return chain;
  const next = chain.slice();
  next[index] = { ...member, excluded };
  return next;
}

export function poolOrderEntries(chain: LLMPoolMember[]): LLMPoolOrderEntry[] {
  return chain.map((member, index) => ({
    id: Number(member.profile_id),
    priority: chain.length - index,
    pool_exclude: member.active ? false : member.excluded,
  }));
}
