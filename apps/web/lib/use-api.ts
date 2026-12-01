"use client";

import {
  useCallback,
  useEffect,
  useRef,
  useState,
  useSyncExternalStore,
} from "react";

import { errorMessage } from "@/lib/api";
import {
  getCachedEntry,
  loadWithCache,
  subscribeApiCache,
} from "@/lib/api-cache";

const DEFAULT_STALE_TIME_MS = 15_000;

type ReqState = {
  key: string;
  error: string | null;
};

type UseApiOptions = {
  staleTimeMs?: number;
};

function serverNoCache(): undefined {
  return undefined;
}

/**
 * Data hook with session-scoped in-memory SWR cache and request deduplication.
 * Cache is cleared automatically on login/logout and 401 responses, and marked
 * stale on any mutating request so revisits render immediately without flash.
 */
export function useApi<T>(
  loader: () => Promise<T>,
  key: string,
  options: UseApiOptions = {},
) {
  const staleTimeMs = options.staleTimeMs ?? DEFAULT_STALE_TIME_MS;
  const loaderRef = useRef(loader);
  const [nonce, setNonce] = useState(0);
  const lastForcedNonceRef = useRef(0);
  const [reqState, setReqState] = useState<ReqState>({ key: "", error: null });

  const entry = useSyncExternalStore(
    subscribeApiCache,
    () => getCachedEntry<T>(key),
    serverNoCache,
  );

  const requestKey = `${key}:${nonce}`;

  // Keep the latest loader without touching refs during render.
  useEffect(() => {
    loaderRef.current = loader;
  });

  useEffect(() => {
    const forced = nonce !== lastForcedNonceRef.current;
    lastForcedNonceRef.current = nonce;

    const latest = getCachedEntry<T>(key);
    const fresh =
      latest !== undefined &&
      !latest.stale &&
      Date.now() - latest.fetchedAt < staleTimeMs;

    if (!forced && fresh) {
      return;
    }

    let active = true;
    loadWithCache(key, () => loaderRef.current(), forced)
      .then(() => {
        if (active) setReqState({ key: requestKey, error: null });
      })
      .catch((error) => {
        if (active) {
          setReqState({ key: requestKey, error: errorMessage(error) });
        }
      });

    return () => {
      active = false;
    };
  }, [requestKey, key, nonce, staleTimeMs]);

  const data = entry !== undefined ? entry.data : null;
  const currentDone = reqState.key === requestKey;
  const loading = entry === undefined && !currentDone;
  const error = currentDone ? reqState.error : null;

  const reload = useCallback(() => setNonce((n) => n + 1), []);

  return { data, loading, error, reload };
}

/** Tracks a one-shot async action (submit, approve, void, ...). */
export function useAction() {
  const [pending, setPending] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [success, setSuccess] = useState<string | null>(null);

  const run = useCallback(
    async <T>(action: () => Promise<T>, successMessage?: string) => {
      setPending(true);
      setError(null);
      setSuccess(null);
      try {
        const result = await action();
        if (successMessage) setSuccess(successMessage);
        return result;
      } catch (err) {
        setError(errorMessage(err));
        return null;
      } finally {
        setPending(false);
      }
    },
    [],
  );

  return { pending, error, success, run };
}
