import {
  createRequests,
  isRequestAction,
  type RequestAction,
  type Requests,
  requestReducer,
} from "@/lib/reducers/request";
import { setSlice } from "@/lib/reducers/slice";
import type { LLMProfile, LLMRetryOverride } from "@/lib/types";

export function profileAffinityModes(
  profile?: Partial<LLMProfile> | null,
): Pick<ProfileForm, "sessionHeaderMode" | "sessionRecoveryMode" | "promptCacheKeyMode"> {
  return {
    sessionHeaderMode: profile?.session_header_mode ?? (profile?.session_header_key?.trim() ? "custom" : "off"),
    sessionRecoveryMode: profile?.session_recovery_mode ?? "off",
    promptCacheKeyMode: profile?.prompt_cache_key_mode ?? "off",
  };
}

// BRTEX exposes the OpenAI Responses API first, then Chat Completions, then
// Anthropic. Other wire formats remain backend-compatible but are not offered
// by the profile editor.
export type ProfileFormat = "openai-responses" | "openai" | "anthropic";
export const DEFAULT_PROFILE_FORMAT: ProfileFormat = "openai-responses";

export type ProfileForm = {
  name: string;
  format: ProfileFormat;
  /** The "Custom OpenAI-compatible" preset: UI-only, selects the openai format, never stored. */
  compatPreset: boolean;
  model: string;
  baseUrl: string;
  proxy: string;
  apiKey: string;
  rps: string;
  rpm: string;
  /** Context window (K tokens); 0 = default 200K. */
  cw: string;
  /** EUR per 1M tokens; "0" = unset. */
  prices: { input: string; output: string; cacheRead: string; cacheWrite: string };
  thinkingType: string;
  effort: string;
  /** Pool order; higher = tried earlier. */
  priority: string;
  poolExclude: boolean;
  /** true = streaming (default); false = non-streaming. */
  streaming: boolean;
  /** Per-reply output cap; 0 = not sent. */
  maxTokens: string;
  /** Which field name carries the cap; the "none" sentinel = max_tokens. */
  maxTokensField: string;
  sessionHeaderMode: NonNullable<LLMProfile["session_header_mode"]>;
  sessionRecoveryMode: NonNullable<LLMProfile["session_recovery_mode"]>;
  promptCacheKeyMode: NonNullable<LLMProfile["prompt_cache_key_mode"]>;
  /** Custom session header name; only sent in custom mode. */
  sessionHeaderKey: string;
  /** Custom User-Agent; empty = keep the default UA. */
  userAgent: string;
  /** Retry override for this profile; all 0 = follow the global. */
  retry: LLMRetryOverride;
};

export type ModelPicker = {
  items: string[];
  open: boolean;
  /** Filter text for the loaded list; reset on open/close. */
  query: string;
};

type ProfileSheetRequest = "test" | "save" | "models";

export type ProfileSheetState = {
  form: ProfileForm;
  keyHint: string;
  models: ModelPicker;
  requests: Requests<ProfileSheetRequest>;
};

export type ProfileSheetAction =
  | RequestAction<ProfileSheetRequest>
  | { type: "opened"; form: ProfileForm; keyHint: string }
  | {
      type: "formFieldChanged";
      patch: Partial<ProfileForm>;
    }
  | { type: "modelsLoadStarted" }
  | { type: "modelsLoaded"; models: string[] }
  | { type: "modelsOpenChanged"; open: boolean }
  | { type: "modelQueryChanged"; query: string }
  | { type: "modelPicked"; model: string };

const CLOSED_PICKER: ModelPicker = { items: [], open: false, query: "" };

export function createProfileSheetState(form: ProfileForm, keyHint: string): ProfileSheetState {
  return { form, keyHint, models: CLOSED_PICKER, requests: createRequests(["test", "save", "models"]) };
}

export function profileSheetReducer(state: ProfileSheetState, action: ProfileSheetAction): ProfileSheetState {
  if (isRequestAction<ProfileSheetRequest>(action)) {
    return setSlice(state, "requests", requestReducer(state.requests, action));
  }
  switch (action.type) {
    case "opened":
      // Busy flags are left alone: they belong to requests that may still be in flight.
      return { ...state, form: action.form, keyHint: action.keyHint, models: CLOSED_PICKER };
    case "formFieldChanged":
      return { ...state, form: { ...state.form, ...action.patch } };
    case "modelsLoadStarted":
      return {
        ...state,
        models: { ...state.models, items: [], query: "" },
        requests: requestReducer<ProfileSheetRequest>(state.requests, { type: "request/started", key: "models" }),
      };
    case "modelsLoaded":
      return { ...state, models: { ...state.models, items: action.models, open: true } };
    case "modelsOpenChanged":
      return {
        ...state,
        models: { ...state.models, open: action.open, query: action.open ? state.models.query : "" },
      };
    case "modelQueryChanged":
      return { ...state, models: { ...state.models, query: action.query } };
    case "modelPicked":
      return { ...state, form: { ...state.form, model: action.model }, models: { ...state.models, open: false } };
  }
}
