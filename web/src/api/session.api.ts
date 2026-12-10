import { ApiError, get, post } from "./client";

export type Session = { user: string };

// the signed-in session, or null when there is none
export async function getSession(): Promise<Session | null> {
  try {
    return await get<Session>("session");
  } catch (e) {
    if (e instanceof ApiError && e.status === 401) return null;
    throw e;
  }
}

export function signIn(user: string, password: string): Promise<Session> {
  return post<Session>("login", { user, password });
}

export function signOut(): Promise<void> {
  return post<void>("logout");
}
