"use client";

import { useId, useRef, useState, type ReactNode } from "react";
import { bearer, useToken } from "./token";

// One change the page can ask the server to make.
export type Write = {
  question: string; // what the person confirms, in full
  confirm: string; // the label of the button that does it
  path: string; // a POST route of this app
  body?: unknown;
  done: string; // said after the server accepted it
};

// useWrite gives a table its writes: ask(write) opens a confirmation, and
// only its confirm button sends anything. ui is the confirmation dialog and
// the line that says what the server answered; the table renders it once.
export function useWrite(): { ask: (w: Write) => void; ui: ReactNode } {
  const token = useToken();
  const dialog = useRef<HTMLDialogElement>(null);
  const question = useId();
  const [write, setWrite] = useState<Write | null>(null);
  const [result, setResult] = useState<{ ok: boolean; text: string } | null>(null);

  function ask(w: Write) {
    setResult(null);
    setWrite(w);
    // A modal <dialog>: the browser keeps focus inside it, closes it on
    // Escape and puts focus back on the button that opened it.
    dialog.current?.showModal();
  }

  async function send(w: Write) {
    dialog.current?.close();
    try {
      const res = await fetch(w.path, {
        method: "POST",
        headers: bearer(token),
        body: w.body === undefined ? undefined : JSON.stringify(w.body),
      });
      if (res.ok) {
        setResult({ ok: true, text: `Done: ${w.done}` });
        return;
      }
      // The server's own sentence says why.
      const why = (await res.text()).trim();
      const hint = res.status === 401 ? " Sign in with your API token at the top of the page." : "";
      setResult({ ok: false, text: `Refused: ${why}.${hint}` });
    } catch {
      setResult({ ok: false, text: "No answer from the page's server. Look at the audit log before trying again." });
    }
  }

  const ui = (
    <>
      <dialog ref={dialog} aria-labelledby={question}>
        <p id={question}>{write?.question}</p>
        <p className="buttons">
          {/* Cancel comes first, so Enter on a just-opened dialog changes nothing. */}
          <button type="button" autoFocus onClick={() => dialog.current?.close()}>Cancel</button>
          <button type="button" onClick={() => write && send(write)}>{write?.confirm}</button>
        </p>
      </dialog>
      {result && (
        <p role={result.ok ? "status" : "alert"} className={result.ok ? undefined : "problem"}>
          {result.text}
        </p>
      )}
    </>
  );
  return { ask, ui };
}
