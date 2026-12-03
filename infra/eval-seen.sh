#!/usr/bin/env bash
# What the model sees of kiff/tafs at one commit, item by item, for
# infra/eval-touched.sh to compare (eval/suites.json's seen):
#
#	infra/eval-seen.sh <tafs checkout> <out dir>
#
# - <out>/core.json is Setup's definition (setup.json) without its list of
#   skills: Coach's core instructions, with each skill's line in their map, its
#   model, effort, wording rules and the names of its tools.
# - <out>/coach-tools.json is Coach's tools as tafs cloud serves them
#   (coach.ts' TOOLS): each one's name, description and schema, which
#   setup.json names only.
# - <out>/skill/<name>.json is each skill setup.json names, at the version it
#   names: every file of that package, so a skill counts as changed only when
#   its own content or version did.
# - <out>/def/<file> is every other definition infra/eval-definitions.sh
#   writes (each job's, the hand-off's, the doors' requests, the recipes'), as
#   the Eval reads it.
#
# Anything it can't write fails it, and eval-touched.sh then counts every
# suite as touched.
set -euo pipefail
[ $# -eq 2 ] || { echo "usage: $0 <tafs checkout> <out dir>" >&2; exit 2; }
tafs=$(cd "$1" && pwd)
defs=$(mktemp -d)
trap 'rm -rf "$defs"' EXIT
"$(dirname "$0")/eval-definitions.sh" "$tafs" "$defs" >&2
rm -rf "$2"
mkdir -p "$2"
out=$(cd "$2" && pwd)
node --input-type=module - "$tafs/runtime/dist" "$defs" "$out" <<'JS'
import { existsSync, mkdirSync, readdirSync, readFileSync, statSync, writeFileSync } from "node:fs";
import { join, relative, sep } from "node:path";
import { pathToFileURL } from "node:url";
const [dist, defs, out] = process.argv.slice(2);
const write = (f, v) => writeFileSync(join(out, f), JSON.stringify(v, null, 2) + "\n");
const setup = JSON.parse(readFileSync(join(defs, "setup.json"), "utf8"));
if (!Array.isArray(setup.skills)) throw new Error("setup.json names no skills");
const { skills, ...core } = setup;
write("core.json", core);
const { TOOLS } = await import(pathToFileURL(join(dist, "cloud/coach.js")).href);
if (!Array.isArray(TOOLS) || TOOLS.length === 0) throw new Error("cloud/coach.js has no TOOLS");
write("coach-tools.json", TOOLS);
mkdirSync(join(out, "skill"));
mkdirSync(join(out, "def"));
const files = (dir) => readdirSync(dir).sort().flatMap((f) => (statSync(join(dir, f)).isDirectory() ? files(join(dir, f)) : [join(dir, f)]));
for (const s of skills) {
  const dir = join(defs, "skills", s.name, String(s.version));
  if (!existsSync(dir)) throw new Error(`skill ${s.name}@${s.version} isn't in the skills tree`);
  if (existsSync(join(out, "skill", `${s.name}.json`))) throw new Error(`skill ${s.name} is named twice`);
  const content = Object.fromEntries(files(dir).map((f) => [relative(dir, f).split(sep).join("/"), readFileSync(f, "utf8")]));
  write(join("skill", `${s.name}.json`), { ...s, files: content });
}
for (const f of readdirSync(defs).sort()) {
  if (!f.endsWith(".json") || f === "setup.json" || f === "source.json") continue;
  writeFileSync(join(out, "def", f), readFileSync(join(defs, f)));
}
console.error(`seen: core, ${TOOLS.length} Coach tools, ${skills.length} skills, ${readdirSync(join(out, "def")).length} definitions`);
JS
