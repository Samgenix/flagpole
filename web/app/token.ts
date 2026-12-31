"use client";

import { useSyncExternalStore } from "react";

// The API token lives in sessionStorage: this tab only, gone when the tab
// closes. It is never put in a cookie or a URL.
const KEY = "flagpole-token";

function subscribe(changed: () => void) {
  window.addEventListener(KEY, changed);
  return () => window.removeEventListener(KEY, changed);
}

// useToken is the token this tab is signed in with, or "".
export function useToken(): string {
  return useSyncExternalStore(subscribe, () => sessionStorage.getItem(KEY) ?? "", () => "");
}

// setToken signs in, or signs out with "".
export function setToken(token: string) {
  if (token) sessionStorage.setItem(KEY, token);
  else sessionStorage.removeItem(KEY);
  window.dispatchEvent(new Event(KEY));
}

// bearer is the header that carries the token, or none without a token.
export function bearer(token: string): HeadersInit {
  return token ? { Authorization: `Bearer ${token}` } : {};
}
