const HTTP_ORIGIN_RE = /^https?:\/\//i;

function normalizeHttpBase(raw: string | undefined): string | null {
  const trimmed = raw?.trim().replace(/\/+$/, "");
  if (!trimmed || !HTTP_ORIGIN_RE.test(trimmed)) return null;
  return trimmed;
}

/**
 * Resolve a PM provider webhook URL into an absolute HTTP(S) URL when possible.
 *
 * Resolution order:
 *  1. Absolute `webhookUrl` returned by the server (`CODEOPC_PUBLIC_URL` / `AppURL`).
 *  2. `apiBaseUrl` + relative webhook path (desktop apps or split web/API hosts).
 *  3. `currentOrigin` + relative webhook path (same-origin web app; skips `file://` or `app://`).
 *  4. Raw `webhookUrl` fallback when no valid HTTP(S) base exists.
 */
export function resolvePMWebhookUrl(params: {
  webhookUrl?: string | null;
  apiBaseUrl?: string;
  currentOrigin?: string;
}): string | undefined {
  const raw = params.webhookUrl?.trim();
  if (!raw) return undefined;
  if (HTTP_ORIGIN_RE.test(raw)) return raw;

  const path = raw.startsWith("/") ? raw : `/${raw}`;
  const base = normalizeHttpBase(params.apiBaseUrl) ?? normalizeHttpBase(params.currentOrigin);
  return base ? `${base}${path}` : raw;
}
