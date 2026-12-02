import { useCallback, useEffect, useRef } from "react";

/**
 * Run `task` now and then `intervalMs` after each run finishes, until unmount or `deps` change, so a
 * slow daemon never piles up overlapping requests. `task` gets `live()` and must not touch state once
 * it returns false. Returns a function that runs `task` out of turn.
 */
export function usePoll(task: (live: () => boolean) => Promise<unknown>, intervalMs: number, deps: readonly unknown[]): () => void {
  const taskRef = useRef(task);
  taskRef.current = task;
  const nudge = useRef<() => void>(() => undefined);
  useEffect(() => {
    let live = true;
    let timer: number | undefined;
    const run = async () => {
      window.clearTimeout(timer);
      await taskRef.current(() => live);
      if (live) timer = window.setTimeout(() => void run(), intervalMs);
    };
    nudge.current = () => void run();
    void run();
    return () => {
      live = false;
      window.clearTimeout(timer);
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [intervalMs, ...deps]);
  return useCallback(() => nudge.current(), []);
}
