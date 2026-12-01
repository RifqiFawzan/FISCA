export type CacheEntry<T> = {
  data: T;
  stale: boolean;
  fetchedAt: number;
};

const MAX_CACHE_ENTRIES = 120;
const cache = new Map<string, CacheEntry<unknown>>();
const inFlight = new Map<string, Promise<unknown>>();
const listeners = new Set<() => void>();

function emit() {
  for (const listener of listeners) listener();
}

export function subscribeApiCache(listener: () => void): () => void {
  listeners.add(listener);
  return () => {
    listeners.delete(listener);
  };
}

export function getCachedEntry<T>(key: string): CacheEntry<T> | undefined {
  return cache.get(key) as CacheEntry<T> | undefined;
}

export function setCachedEntry<T>(key: string, data: T) {
  if (cache.size >= MAX_CACHE_ENTRIES && !cache.has(key)) {
    const oldest = cache.keys().next().value;
    if (oldest !== undefined) cache.delete(oldest);
  }
  cache.set(key, { data, stale: false, fetchedAt: Date.now() });
  emit();
}

/**
 * Marks cached reads stale after a successful mutation while retaining data
 * in memory so screens render immediately and refresh in the background.
 */
export function markApiCacheStale() {
  let changed = false;
  for (const [k, entry] of cache.entries()) {
    if (!entry.stale) {
      cache.set(k, { ...entry, stale: true });
      changed = true;
    }
  }
  inFlight.clear();
  if (changed) emit();
}

export function clearApiCache() {
  if (cache.size === 0 && inFlight.size === 0) return;
  cache.clear();
  inFlight.clear();
  emit();
}

/** Deduplicates concurrent identical GET loaders while bypassing on forced reload. */
export function loadWithCache<T>(
  key: string,
  loader: () => Promise<T>,
  force = false,
): Promise<T> {
  if (!force) {
    const existing = inFlight.get(key) as Promise<T> | undefined;
    if (existing) return existing;
  }

  const pending = loader().then((data) => {
    setCachedEntry(key, data);
    return data;
  });

  const tracked = pending.finally(() => {
    if (inFlight.get(key) === tracked) {
      inFlight.delete(key);
    }
  });
  inFlight.set(key, tracked);
  return tracked;
}
