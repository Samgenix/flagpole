"use client";

import { useState, type FormEvent } from "react";
import { bearer, setToken, useToken } from "./token";

export default function SignIn() {
  const token = useToken();
  const [problem, setProblem] = useState("");

  async function signIn(e: FormEvent<HTMLFormElement>) {
    e.preventDefault();
    const form = e.currentTarget;
    const entered = String(new FormData(form).get("token")).trim();
    // The audit log is the one read that needs a token, so asking for it
    // tells whether the server accepts this one.
    const res = await fetch("/api/audit", { cache: "no-store", headers: bearer(entered) }).catch(() => null);
    if (res?.ok) {
      setProblem("");
      setToken(entered);
    } else {
      setProblem(res?.status === 401 ? "The server did not accept this token." : "Cannot reach the flagpole server.");
      form.querySelector("input")?.focus();
    }
  }

  return (
    <section aria-labelledby="sign-in-heading">
      <h2 id="sign-in-heading">Sign in</h2>
      {token ? (
        <p>
          {/* A token is "<person>.<secret>"; only the name is shown. */}
          Signed in as <strong>{token.split(".")[0]}</strong> in this tab.{" "}
          <button type="button" onClick={() => setToken("")}>Sign out</button>
        </p>
      ) : (
        <form onSubmit={signIn} className="fields">
          <label htmlFor="token">API token</label>
          <input id="token" name="token" type="password" required autoComplete="off" spellCheck={false} aria-describedby="token-note" />
          <button>Sign in</button>
        </form>
      )}
      {problem && !token && <p role="alert" className="problem">{problem}</p>}
      <p className="note" id="token-note">
        Reading needs no token, except the audit log. Every change needs the
        token of an owner of the tenant; the server operator creates one with{" "}
        <code>server -new-token &lt;name&gt;</code>. The page keeps it for
        this browser tab only and forgets it when the tab closes.
      </p>
    </section>
  );
}
