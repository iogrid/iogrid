// Liveness probe target. The k8s Deployment's livenessProbe hits
// GET /healthz (infra/k8s/base/web/deployment.yaml). Without this route
// Next.js returns 404 → the probe fails → the container is killed and
// restarted in a crashloop, so NO new web image ever rolls out (prod web
// silently froze ~14 days on the old ReplicaSet). Keep it dependency-free:
// liveness means "the process is up and serving", nothing more.
//
// The header says which commit of main the image is from: scripts/website-is-current.mjs
// asks for it once a day. An image that nobody told it (web/Dockerfile) has none.
export const dynamic = "force-dynamic";

export function GET() {
  const headers = new Headers({ "content-type": "text/plain; charset=utf-8", "cache-control": "no-store" });
  const commit = process.env.IOGRID_COMMIT;
  if (commit) headers.set("x-iogrid-commit", commit);
  return new Response("ok", { status: 200, headers });
}
