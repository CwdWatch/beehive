// REST helpers for the `bh-web` endpoints that are not daemon wire traffic. A missing endpoint
// (404/501) is reported as `BackendUnavailable` so panels can degrade with a clear note.
export class BackendUnavailable extends Error {
  constructor(readonly endpoint: string) {
    super(`The web backend does not provide ${endpoint} yet`);
  }
}

export const jsonBody = (method: string, body: unknown): RequestInit => ({ method, headers: { "content-type": "application/json" }, body: JSON.stringify(body) });

async function request(path: string, init?: RequestInit): Promise<string> {
  const response = await fetch(`/api${path}`, { credentials: "same-origin", ...init });
  if (response.status === 404 || response.status === 501) throw new BackendUnavailable(`/api${path.split("?")[0]}`);
  const text = await response.text();
  if (!response.ok) {
    let message = text;
    try {
      const parsed = JSON.parse(text);
      message = parsed.error ?? parsed.message ?? text;
    } catch {
      /* plain text error */
    }
    throw new Error(message || response.statusText);
  }
  return text;
}

export async function send<T>(path: string, init?: RequestInit): Promise<T> {
  const text = await request(path, init);
  return (text ? JSON.parse(text) : {}) as T;
}

export const sendText = request;
