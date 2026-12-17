import { useCallback, useEffect, useState } from "react";

const read = <T>(key: string, init: T, ok: (v: unknown) => boolean): T => {
  try {
    const v = JSON.parse(localStorage.getItem(`magpie.${key}`) ?? "null");
    return v !== null && ok(v) ? (v as T) : init;
  } catch {
    return init;
  }
};

// useKept is a value this browser keeps under magpie.<key>, as another of
// its tabs changes it too; ok tells a kept value still good
export function useKept<T>(key: string, init: T, ok: (v: unknown) => boolean): [T, (v: T) => void] {
  const [v, setV] = useState(() => read(key, init, ok));
  useEffect(() => {
    const on = (e: StorageEvent) => {
      if (e.key === `magpie.${key}`) setV(read(key, init, ok));
    };
    addEventListener("storage", on);
    return () => removeEventListener("storage", on);
    // init and ok are the caller's constants
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [key]);
  const set = useCallback(
    (next: T) => {
      setV(next);
      try {
        localStorage.setItem(`magpie.${key}`, JSON.stringify(next));
      } catch {
        // a browser that keeps nothing keeps it for this page only
      }
    },
    [key],
  );
  return [v, set];
}
