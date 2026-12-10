import { useEffect, useState } from "react";

// Hash routes keep the embedded static server trivial: `#/sessions` (home) and `#/session/<activeSessionId>`.
export type Route =
  | { name: "sessions"; picker?: boolean; pickerLaunch?: boolean; sessionDir?: string; continuation?: { id: string; path: string; cwd: string; launch: boolean; sessionDir?: string } }
  | { name: "session"; activeSessionId: string };

export function parseRoute(hash: string): Route {
  const [path, query] = hash.replace(/^#\/?/, "").split("?", 2);
  const parts = path.split("/").filter(Boolean);
  if (parts[0] === "sessions" && query) {
    const params = new URLSearchParams(query);
    if (params.get("picker") === "1") return { name: "sessions", picker: true, pickerLaunch: params.get("launch") === "1", sessionDir: params.get("sessionDir") ?? undefined };
    const id = params.get("continue"), file = params.get("path"), cwd = params.get("cwd");
    if (id && file && cwd) return { name: "sessions", continuation: { id, path: file, cwd, launch: params.get("launch") === "1", sessionDir: params.get("sessionDir") ?? undefined } };
  }
  if (parts[0] === "session" && parts[1]) return { name: "session", activeSessionId: decodeURIComponent(parts[1]) };
  return { name: "sessions" };
}

export function hrefFor(route: Route): string {
  switch (route.name) {
    case "session":
      return `#/session/${encodeURIComponent(route.activeSessionId)}`;
    case "sessions": {
      if (!route.picker) return "#/sessions";
      const params = new URLSearchParams({ picker: "1" });
      if (route.sessionDir !== undefined) params.set("sessionDir", route.sessionDir);
      if (route.pickerLaunch) params.set("launch", "1");
      return `#/sessions?${params}`;
    }
  }
}

export function navigate(route: Route): void {
  location.hash = hrefFor(route);
}

export function watchRoute() {
  const initialHash = location.hash;
  let leftRoute = false;
  const markDeparture = (event: HashChangeEvent) => { if (!event.newURL || new URL(event.newURL).hash !== initialHash) leftRoute = true; };
  window.addEventListener("hashchange", markDeparture);
  return { initialHash, current: () => !leftRoute && location.hash === initialHash, dispose: () => window.removeEventListener("hashchange", markDeparture) };
}

export function useRoute(): Route {
  const [route, setRoute] = useState(() => parseRoute(location.hash));
  useEffect(() => {
    const onChange = () => setRoute(parseRoute(location.hash));
    window.addEventListener("hashchange", onChange);
    return () => window.removeEventListener("hashchange", onChange);
  }, []);
  return route;
}
