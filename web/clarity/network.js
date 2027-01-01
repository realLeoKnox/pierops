// A missing or ambiguous explicit target must never silently select another network.
export const networkViews = ["fabric", "fabric-health", "alerts"];
export function networkID() {
  const ids = new URLSearchParams(location.search).getAll("network");
  if (!ids.length) return null;
  const id = Number(ids[0]);
  return ids.length === 1 && Number.isSafeInteger(id) && id > 0 && String(id) === ids[0] ? id : 0;
}
export function pinNetwork(id, signal) {
  if (signal.aborted) return;
  if (!Number.isSafeInteger(id) || id <= 0) throw Error();
  const url = new URL(location.href);
  url.searchParams.set("network", id);
  if (url.href !== location.href) history.replaceState(null, "", url);
  for (const anchor of document.querySelectorAll("#nav a, #tool a[data-network]")) {
    const target = new URL(anchor.href);
    if (!anchor.hasAttribute("data-network") && !networkViews.includes(target.searchParams.get("view")))
      continue;
    target.searchParams.set("network", id);
    anchor.setAttribute("href", target.pathname + target.search);
  }
}
