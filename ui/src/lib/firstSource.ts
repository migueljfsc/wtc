// What a new installation can connect. No "@/" imports: Node's test runner loads
// this file directly.

interface Sources {
  github: { poller_enabled: boolean; webhook_secret: string };
  gitlab: { poller_enabled: boolean; webhook_secret: string };
  flux: { hmac_key: string };
  argocd: { webhook_secret: string };
  webhooks: unknown[];
}

const DOCS = "https://github.com/migueljfsc/wtc/blob/main/docs/setup/";

/** `ready` means the server is set up for it, so its first event may be on the way. */
export function firstSources(cfg?: Sources): { name: string; brings: string; guide: string; ready: boolean }[] {
  const scm = (s?: { poller_enabled: boolean; webhook_secret: string }) => !!(s?.poller_enabled || s?.webhook_secret);
  return [
    { name: "GitHub", brings: "Builds, merged pull requests and pushes", guide: "github-poller.md", ready: scm(cfg?.github) },
    { name: "GitLab", brings: "Pipelines, merge requests and pushes", guide: "gitlab.md", ready: scm(cfg?.gitlab) },
    { name: "Flux", brings: "Deploys to each cluster", guide: "flux.md", ready: !!cfg?.flux.hmac_key },
    { name: "Argo CD", brings: "Deploys and failing health checks", guide: "argocd.md", ready: !!cfg?.argocd.webhook_secret },
    { name: "Helm, Terraform or a script", brings: "Whatever you run through wtc wrap", guide: "wrap.md", ready: false },
    { name: "Any other tool", brings: "Its own webhook, mapped in the config", guide: "mapping-webhook.md", ready: !!cfg?.webhooks.length },
  ].map((s) => ({ ...s, guide: DOCS + s.guide }));
}
