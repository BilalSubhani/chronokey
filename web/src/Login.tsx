import { useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { api, Unauthorized } from "./api";

export function Login() {
  const qc = useQueryClient();
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);

  const submit = async (e: React.FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    const token = String(new FormData(e.currentTarget).get("token") ?? "").trim();
    setBusy(true);
    setError("");
    try {
      await api.login(token);
      await qc.invalidateQueries({ queryKey: ["session"] });
    } catch (err) {
      setError(
        err instanceof Unauthorized
          ? "That token doesn't match. Copy it again from the server."
          : `Can't log in: ${(err as Error).message}`,
      );
      setBusy(false);
    }
  };

  return (
    <main className="login">
      <form onSubmit={submit}>
        <span className="brand">
          <span className="brand-mark" aria-hidden="true" />
          Chronokey
        </span>
        <h1>Log in</h1>
        <p>
          Paste the API token. It's in <code>chronokey-data/api-token</code> on the server, or in{" "}
          <code>CHRONOKEY_API_TOKEN</code> if you set one.
        </p>
        {/* A username field lets password managers store the token. */}
        <input type="text" name="username" autoComplete="username" value="chronokey" readOnly hidden />
        <div className="field">
          <label htmlFor="token" className="field-label">API token</label>
          <input
            id="token" name="token" type="password" className="input mono" required autoFocus
            autoComplete="current-password" spellCheck={false}
            aria-describedby={error ? "login-error" : undefined}
          />
        </div>
        {error && <p id="login-error" className="error small" role="alert">{error}</p>}
        <button className="button primary" type="submit" disabled={busy}>
          {busy ? "Logging in…" : "Log in"}
        </button>
      </form>
    </main>
  );
}
