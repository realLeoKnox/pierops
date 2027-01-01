// Local documentation check only. Neither imports the application nor sends HTTP.
import assert from "node:assert/strict";
import {execFileSync} from "node:child_process";
import {existsSync, readFileSync} from "node:fs";
import {fileURLToPath} from "node:url";
import {fixture, scenarios} from "../docs/fixtures/clarity.mjs";

const cwd = fileURLToPath(new URL("../", import.meta.url));
const git = (...args) => execFileSync("git", args, {cwd,encoding:"utf8"}).trim();
const guide = readFileSync(new URL("../docs/CLARITY-FRONTEND.md", import.meta.url),"utf8");
const runtime = "0964f775f3ae2cb94d478f995e82b47c78106abe";
const design = "94136b372a0aa651555ca97e5c6b51cf01ef6a95";
assert.ok(guide.includes(runtime) && guide.includes(design));
for (const dir of ["hub","agent"]) assert.ok(guide.includes(git("rev-parse",runtime+":"+dir)),dir);
const prefix = "docs/design/clarity/";
const pages = git("ls-tree","--name-only",design+":"+prefix.slice(0,-1)).split("\n").filter(s=>s.endsWith(".html"));
const mapped = [...guide.matchAll(/^\| `([\w-]+\.html)` \|/gm)].map(m=>m[1]);
assert.equal(pages.length,19);
assert.deepEqual(mapped.sort(),pages.sort());
for (const [,target] of guide.matchAll(/\]\(([^)#]+)(?:#[^)]*)?\)/g)) {
  if (!target.startsWith("https:")) assert.ok(existsSync(new URL("../docs/"+target,import.meta.url)),target);
}

// Resolve the named Gin groups in this candidate's router, not proposed SPA views.
const router = git("show",runtime+":hub/web/router/router.go");
const groups = new Map([["r",""]]);
const routes = new Set();
for (const line of router.split("\n")) {
  const group = line.match(/^\s*(\w+) := (\w+)\.Group\("([^"]+)"/);
  if (group && groups.has(group[2])) groups.set(group[1],groups.get(group[2])+group[3]);
  const call = line.match(/^\s*(\w+)\.(GET|HEAD|PUT|POST|DELETE)\("([^"]+)"/);
  if (call && groups.has(call[1])) routes.add(call[2]+" "+groups.get(call[1])+call[3]);
}
const endpoints = [...guide.matchAll(/`(GET|HEAD|POST|PUT|DELETE|WS) (\/api\/[^?` ]+)(?:\?[^`]*)?`/g)];
assert.ok(endpoints.length>=50);
for (const [,verb,path] of endpoints) {
  const route = (verb==="WS"?"GET":verb)+" "+path;
  assert.ok(routes.has(route),route);
}
for (const name of scenarios) {
  assert.ok(guide.includes(name),name);
  const {method,path} = fixture(name);
  const key = method+" "+path.split("?")[0];
  assert.ok([...routes].some(route=>new RegExp("^"+route.replace(/:[\w]+/g,"[^/]+")+"$").test(key)),name);
}
const {data} = fixture("summary").body;
assert.ok(!("cpu_usage" in data.nodes[1]));
assert.equal(data.nodes[0].cpu_usage,0);
data.nodes.length=0;
assert.equal(fixture("summary").body.data.nodes.length,2);
assert.equal(fixture("guest").body.logged_in,false);
assert.equal(fixture("forbidden").status,403);
assert.equal(fixture("stalePolicy").status,409);
assert.equal(fixture("terminalBlocked").status,409);
assert.equal(fixture("observedDenied").body.data.observed.status,"permission_denied");
const [alert] = fixture("acknowledged").body.data;
assert.ok(alert.acknowledged_at && !alert.closed_at);
assert.ok(fixture("stalePolicy").request.expected_version<fixture("ownerPolicy").body.data.version);
const points = fixture("history").body.data.series[1].points;
assert.equal(points[0].value,0);
assert.equal(points[1].value,null);
assert.equal(points[1].loss,100);
assert.equal(points[2].loss_approximate,true);
assert.throws(()=>fixture("unmatched"));
console.log("Clarity handoff:",mapped.length,"pages,",endpoints.length,"route references,",scenarios.length,"offline scenarios");
