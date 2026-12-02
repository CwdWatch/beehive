import type { Tone } from "./ui/bits";
import { untilTime } from "./ui/format";

/** One provider as the daemon's `get_provider_status` serves it. */
export type ProviderStatus = {
  id: string;
  login: "oauth" | "apiKey";
  state: "ok" | "unverified" | "expired" | "error";
  message?: string | null;
  account?: string | null;
  plan?: string | null;
  fiveHour?: { usedPercent: number; resetsAt?: string | null } | null;
  weekly?: { usedPercent: number; resetsAt?: string | null } | null;
  balance?: { amount: number; currency: string } | null;
  modelCount: number;
  daybreakBlueModels?: string[] | null;
  details: { label: string; value: string }[];
};

export type Meter = { label: string; percent: number; tone: Tone; resets: string };
export type Card = {
  id: string;
  title: string;
  login: string;
  tone: Tone;
  state: string;
  message: string;
  identity: string;
  meters: Meter[];
  balance: string;
  rows: { label: string; value: string }[];
};

const STATE: Record<ProviderStatus["state"], { tone: Tone; text: string }> = {
  ok: { tone: "success", text: "ok" },
  unverified: { tone: "neutral", text: "saved" },
  expired: { tone: "warning", text: "expired" },
  error: { tone: "error", text: "error" },
};

const meterTone = (percent: number): Tone => (percent >= 90 ? "error" : percent >= 70 ? "warning" : "success");

const meter = (label: string, window: ProviderStatus["fiveHour"], now: number): Meter[] =>
  window ? [{ label, percent: Math.round(window.usedPercent), tone: meterTone(window.usedPercent), resets: window.resetsAt ? untilTime(window.resetsAt, now) : "" }] : [];

const money = (balance: NonNullable<ProviderStatus["balance"]>) =>
  `${balance.currency === "USD" ? "$" : `${balance.currency} `}${balance.amount.toFixed(2)}`;

/** The display model of one provider card; `names` maps provider ids to display names. */
export function cardModel(provider: ProviderStatus, names: Record<string, string>, now = Date.now()): Card {
  const state = STATE[provider.state];
  const rows = [...provider.details];
  if (provider.daybreakBlueModels) rows.push({ label: "Daybreak Blue", value: provider.daybreakBlueModels.join(", ") || "none advertised" });
  if (provider.modelCount > 0) rows.push({ label: "Models", value: String(provider.modelCount) });
  return {
    id: provider.id,
    title: names[provider.id] ?? provider.id,
    login: provider.login === "oauth" ? "subscription" : "api key",
    tone: state.tone,
    state: state.text,
    message: provider.message ?? "",
    identity: [provider.account, provider.plan].filter(Boolean).join(" · "),
    meters: [...meter("5-hour", provider.fiveHour, now), ...meter("Weekly", provider.weekly, now)],
    balance: provider.balance ? money(provider.balance) : "",
    rows,
  };
}
