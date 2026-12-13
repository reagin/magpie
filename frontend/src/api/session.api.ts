import { ApiError, get, post } from "./client";

// Session is who is signed in, and where their picture is ("" for none)
export type Session = { user: string; avatar?: string };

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

// setAvatar keeps a picture, sent as a data URL, for the signed-in user;
// "" takes it away. The answer is the session as it now is.
export function setAvatar(image: string): Promise<Session> {
  return post<Session>("avatar", { image });
}
