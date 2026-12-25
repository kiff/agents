"""Says which settings of kiff/agents aren't alike on its two servers, as infra/settings.tsv has them.

settings_alike.py <settings.tsv> <a directory of this computer's> <this server's name> < its settings, as JSON

What this server has is kept in the directory for the other's next deploy: the start of its value's hash for a setting both
have the same, that it's set for one each has its own, and nothing of a server's own, its keys among them. Only names are
written out, and nothing here stops a deploy.
"""
import hashlib
import json
import os
import re
import sys


def differences(kinds, here, there):
    for name, kind in sorted(kinds.items()):
        a, b = here.get(name), there.get(name)
        if kind == "own" or a == b or (kind == "each" and a and b):
            continue
        yield name, "another value" if a and b else "missing here" if b else "missing there"


def main(tsv, kept, server):
    if not re.fullmatch(r"[A-Za-z0-9_-]{1,64}", server):
        sys.exit("a server's name is letters, digits, - and _")
    with open(tsv, encoding="utf-8") as f:
        kinds = dict(line.rstrip("\n").split("\t")[:2] for line in f if line.strip() and not line.startswith("#"))
    values = json.load(sys.stdin) or {}
    here = {k: hashlib.sha256(v.encode()).hexdigest()[:12] if kinds.get(k) == "same" else "set"
            for k, v in values.items() if v and kinds.get(k) in ("same", "each")}
    for name in sorted(k for k, v in values.items() if v and k not in kinds):
        print(f"settings: {name} is set here, and infra/settings.tsv doesn't have it")
    os.makedirs(kept, mode=0o700, exist_ok=True)
    others = sorted(f[:-5] for f in os.listdir(kept) if f.endswith(".json") and f != server + ".json")
    for other in others:
        with open(os.path.join(kept, other + ".json"), encoding="utf-8") as f:
            there = json.load(f)
        unlike = list(differences(kinds, here, there))
        for name, how in unlike:
            print(f"settings: {name}: {how}, beside {other}")
        if not unlike:
            print(f"settings: alike beside {other}")
    if not others:
        print("settings: kept, to be compared at the other server's next deploy from this computer")
    path = os.path.join(kept, server + ".json")
    with os.fdopen(os.open(path, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600), "w", encoding="utf-8") as f:
        json.dump(here, f)


if __name__ == "__main__":
    main(*sys.argv[1:])
