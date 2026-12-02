import { useRef } from "react";
import { wire } from "../wire";
import { rest } from "./api";
import { cardModel, type ProviderStatus } from "./providerStatus";
import { Badge, ErrorLine, Spinner } from "./ui/bits";
import { useAsync } from "./useAsync";

type Loaded = { providers: ProviderStatus[]; names: Record<string, string> };

const load = (refresh: boolean): Promise<Loaded> =>
  Promise.all([
    wire.call<{ providers: ProviderStatus[] }>({ type: "get_provider_status", refresh }, 20000),
    rest.authProviders("login").then(
      ({ providers }) => Object.fromEntries(providers.map((p) => [p.id, p.name])),
      () => ({}),
    ),
  ]).then(([status, names]) => ({ providers: status.providers, names }));

/** The home page's right half: every signed-in provider with what is known about its account. Loads after first paint. */
export function ProviderPanel() {
  const refetch = useRef(false);
  const state = useAsync(() => {
    const refresh = refetch.current;
    refetch.current = false;
    return load(refresh);
  }, []);
  const cards = (state.data?.providers ?? []).map((p) => cardModel(p, state.data?.names ?? {}));
  return (
    <section className="flex h-full min-h-0 flex-col gap-3 overflow-auto p-6" aria-label="Signed-in providers">
      <header className="flex items-center gap-2">
        <h2 className="flex-1 text-sm font-semibold tracking-tight text-fg">Signed-in providers</h2>
        <button className="bh-btn" disabled={state.loading} onClick={() => { refetch.current = true; state.reload(); }}>Refresh</button>
      </header>
      <ErrorLine>{state.error}</ErrorLine>
      {state.loading && !state.data && <Spinner label="Checking providers…" />}
      {state.data && cards.length === 0 && <p className="text-xs text-muted">No provider is signed in.</p>}
      {cards.map((card) => (
        <article key={card.id} className="bh-card flex flex-col gap-2 px-3 py-2.5" data-provider={card.id}>
          <div className="flex flex-wrap items-center gap-2">
            <span className="min-w-0 flex-1 truncate text-sm font-medium">{card.title}</span>
            <Badge>{card.login}</Badge>
            <Badge tone={card.tone}>{card.state}</Badge>
          </div>
          {card.message && <p className="text-xs text-error">{card.message}</p>}
          {card.identity && <p className="truncate text-xs text-muted">{card.identity}</p>}
          {card.balance && <p className="text-xs text-fg">Balance <span className="font-semibold text-primary">{card.balance}</span></p>}
          {card.meters.map((m) => (
            <div key={m.label} className="text-xs">
              <div className="mb-0.5 flex justify-between text-muted"><span>{m.label}</span><span>{m.percent}% used{m.resets ? ` · resets ${m.resets}` : ""}</span></div>
              <div className="h-1.5 overflow-hidden rounded-full bg-line"><div className={`h-full ${m.tone === "error" ? "bg-error" : m.tone === "warning" ? "bg-warning" : "bg-primary"}`} style={{ width: `${Math.min(100, m.percent)}%` }} /></div>
            </div>
          ))}
          {card.rows.length > 0 && (
            <dl className="grid grid-cols-[auto_1fr] gap-x-3 gap-y-0.5 text-xs">
              {card.rows.map((row) => (
                <div key={row.label} className="contents"><dt className="text-dim">{row.label}</dt><dd className="min-w-0 break-words text-muted">{row.value}</dd></div>
              ))}
            </dl>
          )}
        </article>
      ))}
    </section>
  );
}
