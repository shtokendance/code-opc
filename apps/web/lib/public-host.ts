const OFFICIAL_MARKETING_HOSTS = new Set(["codeopc.ai", "www.codeopc.ai"]);

export function isOfficialMarketingHost(hostname: string): boolean {
  const normalized = hostname.trim().toLowerCase().replace(/\.$/, "");
  return OFFICIAL_MARKETING_HOSTS.has(normalized);
}
