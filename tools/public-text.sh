#!/usr/bin/env bash
# This repository is public: its code, docs and tests say each rule as itself, never where it came
# from. So no coordination thread, no PM, no dated rule, no coding session's link, and no team's own name for its lanes.
# Those names are matched by the first 16 hex digits of their SHA-256, so this script doesn't name
# them either, nor the reviewer logins outside CODEOWNERS, where GitHub reads them. Fails with where.
# Every run first proves the check on planted lines ("planted-lane" is a name kept for that), so a
# copy that lost a character fails here rather than passing on everything.
# --text checks what's on stdin instead: a pull request's title, body or review.
set -euo pipefail
cd "$(dirname "$0")/.."
# The script itself comes in on python's stdin, so the text to check goes in through the environment.
# --text FILE checks that file instead; anything more after --text is refused, so a text is never taken for a path.
if [[ "${1:-}" == --text ]]; then
	if [[ $# -gt 2 ]]; then
		echo "--text takes stdin or one file, nothing more" >&2
		exit 1
	fi
	if [[ $# -eq 2 ]]; then PUBLIC_TEXT_IN="$(cat -- "$2")"; else PUBLIC_TEXT_IN="$(cat)"; fi
	export PUBLIC_TEXT_IN
fi
python3 - "$@" <<'PY'
import hashlib, os, re, subprocess, sys

NAMES = set("""
3c32e58c6fc3cf62 20cca48ece26c362 f5068c4b858ead38 fe9c6bd7a66301f4 50077b782480811e
be896ac583d76627 afb42e3f1a4bce7e d419916f176e52d3 bd184cdc7aea9ef8 ab63a9b276c86bec
2ad06b22b301f873 3c00d0a9d4c2eb08 018a7f9527b114ab 94c6cdf43ac3f929 4a25962615e31ac6
d184eb5cf606a3eb d1cac6ef5a9ddbd1 a74b534355e685fc ea0edce134693c74 cb722454717333e5
0344d07edb285217 b19bcb7210dc28b5 6ce2da740ecd217f cc08ee574c0c12ff
21f4f8f2bc86bc89 f7e70b38b6f58885 fd4341df4c430ac6
""".split())
# Reviewer logins: named only where GitHub reads them, in CODEOWNERS.
LOGINS = set("53dd1be914bd441c f66e74c6b8883a1f 3726111e555e250c".split())
MONTH = r"(Jan|Feb|Mar|Apr|May|Jun|Jul|Aug|Sep|Oct|Nov|Dec)[a-z]*"
SAID = re.compile(
    r"kiff/work\b|\b(?i:the) P[M]\b|\bPM's\b|\(PM[ ,)]|\bPM,? [0-9]{1,2}:[0-9]{2}"
    # The credit before a colon, never a clock time's ("4:30 ...:").
    r"|(?<![0-9] )\bPM:"
    r"|\b(review|probe|ask|point|negatives|read) (on|of)\)"
    rf"|\bowner(?:'s|,) [0-9]{{1,2}} {MONTH}\b"
    # A status line's own words: the all-caps hand-off word with an arrow, or a board's line.
    r"|\bREADY\s*(?:→|->)|\bBOARD:"
    # A coding session's own link: private, and it names the session that wrote the change.
    r"|claude\.ai/code/session_"
)
WORD = re.compile(r"(?:^|(?<=[^\w-]))[a-z0-9]+(?:-[a-z0-9]+)*(?=[^\w-]|$)")
SELF, OWNERS = "tools/public-text.sh", ".github/CODEOWNERS"

# A measured spend stays private: what a run, a chat or a suite actually cost. A cap, a ceiling or a limit is a setting
# and may be said. A figure counts as money when it carries its currency (US$3, EUR 3, 3 €) or has cents (0.38, $1.42)
# and no unit after it, so a shell's $1, 2.5 s or 1.2.3 never counts. It's a spend when a spend word comes before it,
# on its line or the one before, and a cap when a cap word comes just before it ("capped at", "-max-cost").
# It's read in a pull request's text and reviews, and in the workflows' lines, where a run's report is close at hand;
# tests and scenarios carry made-up figures by design.
FIGURE = re.compile(
    r"(?P<cur>(?:US\$|€|£|\b(?:USD|EUR|GBP)\s?)\s?[0-9][0-9,]*(?:\.[0-9]+)?"
    r"|\b[0-9][0-9,]*(?:\.[0-9]+)?\s?(?:€|£|(?:USD|EUR|GBP|dollars|euros)\b)"
    r"|(?<![\w{(.$-])\$[0-9]+\.[0-9]{2}(?![\w.%×]))"
    r"|(?<![\w{(.$-])[0-9]+\.[0-9]{2}(?![\w.%×]|\s?(?:ms|s|h|min|hours?|minutes?|seconds?|days?|x|%|[kMG]B)\b)")
# Words that say money went out. A figure with its currency also counts after "measured"; a bare figure doesn't, since a
# measured latency or score is a number too.
# "Cost:" as a heading names a section, often of caps, so the word counts only as a verb.
SPENT = re.compile(r"(?i)\b(?:spent|spends?|billed|came to|our (?:bill|invoice))\b|\bcosts?\b(?!\W{0,3}:)")
MEASURED = re.compile(r"(?i)\bmeasured\b")
CAP_WORD = r"(?:\b(?:caps?|capped|ceilings?|limits?|at most|max(?:imum)?|budget|allowance|stops?|want)\b|-max-[\w-]+)"
CAP_BEFORE = re.compile(rf"(?i){CAP_WORD}[^.;:!?]{{0,24}}$")
CAP_AFTER = re.compile(rf"(?i)^\W{{0,3}}{CAP_WORD}")
# A rate is a price, not a spend: "US$2 per million tokens", "€9 a month".
RATE = re.compile(r"(?i)^\s*(?:per\b|/|an? (?:month|year|week|day|hour|minute|million|seat|person)\b|each\b)")
AFTER_WORD = re.compile(r"(?i)^[^.;!?\n]{0,24}?\b(?:spent|billed)\b")


def spend(path, line, in_text, before=""):
    if not (in_text or path.startswith(".github/")):
        return False
    lead = before + "\n" if before else ""
    for m in FIGURE.finditer(line):
        # Only the sentence the figure is in: what came before its last full stop, or a colon that ends a line (a list's
        # lead-in), is another claim.
        ahead = re.split(r"[.;!?](?:\s|$)|:\s*\n", (lead + line[:m.start()])[-140:])[-1]
        after = line[m.end():]
        if CAP_BEFORE.search(ahead) or CAP_AFTER.search(after) or RATE.search(after):
            continue
        if SPENT.search(ahead) or (m.group("cur") and MEASURED.search(ahead)) or AFTER_WORD.search(after):
            return True
    return False


# Names a pull request's text must not carry, though the code may: the live service's name, which the workflows name.
TEXT_NAMES = {"6661e32e60209123"}


def named(path, line, in_text=False, before=""):
    if SAID.search(line) or spend(path, line, in_text, before):
        return True
    for w in WORD.finditer(line.lower()):
        h = hashlib.sha256(w.group().encode()).hexdigest()[:16]
        if path != OWNERS and (h in NAMES or h in LOGINS or (in_text and h in TEXT_NAMES)):
            return True
    return False


PLANTED = [  # (path, line, whether it must fail)
    ("a.rs", "// planted-lane's note on a review", True),
    ("a.rs", "// as (Planted-Lane) said", True),
    ("a.rs", "// thanks @planted-lane, cc @Planted-Lane", True),
    ("a.md", "the rule from kiff/work, item 3", True),
    ("a.md", "as the " "PM said", True),  # split: older checks grep for the phrase
    ("a.md", "the " "PM's ruling", True),
    ("a.md", "(PM, at noon)", True),
    ("a.md", "the owner's 22 Nov rule", True),
    ("a.md", "the owner, 3 December", True),
    ("a.md", "tafs cloud's words, read at 4:30 PM", False),
    ("a.md", "planted-laneway and replanted-lane are other words", False),
    (OWNERS, "* @planted-lane", False),
    ("a.md", "as the " "PM 20:12 said", True),
    (OWNERS, "# one of the two (the owner, 22 Nov)", True),
    ("a.md", "The " "PM said so", True),  # split: older checks grep for the phrase
    ("a.md", "P" "M: merge it", True),
    ("a.md", "P" "M, 16:03 Paris", True),
    ("a.md", "doors open at 4:30 PM: bring a badge", False),
    ("a.md", "READY → merge", True),
    ("a.md", "BOARD: two open", True),
    ("a.md", "The page is ready to merge; a circuit BOARD; READY_STATE", False),
    ("", "🤖 Generated with [Claude Code](https://claude.com/claude-code)", False),
    ("", "https://claude.ai/code/" "session_0123abc", True),  # split, like the lines above
    ("a.md", "see <https://claude.ai/code/" "session_0123abc> for how", True),
    ("", "_Generated by [Claude Code](https://claude.ai/code)_", False),
    ("a.go", "r.session_id = id", False),
    (".github/workflows/eval.yml", "# the last run spent US$1.42 on the floor", True),
    (".github/workflows/eval.yml", "# measured: $12.40 a chat", True),
    (".github/workflows/eval.yml", "# each suite came to 58 USD", True),
    (".github/workflows/eval.yml", "# a chat spent (replays 0.38 and 0.42, desk 0.23)", True),
    (".github/workflows/eval.yml", "# capped at US$3 a run", False),
    (".github/workflows/eval.yml", "# about 3 times what a run spent; the ceiling is US$30.75", False),
    (".github/workflows/eval.yml", "# what a run spends: -max-cost 1.25", False),
    (".github/workflows/eval.yml", 'run: echo "spent $1 of ${2}"', False),
    (".github/workflows/eval.yml", "# a run spent 2.50 s in setup, on Go 1.22.10", False),
    ("eval/cases/x_test.go", '// want "US$3.00 spent"', False),
]
TEXT_PLANTED = [  # read as a pull request's text or review, (line before, line, whether it must fail)
    ("", "each chat's measured spend: US$1.42, US$0.97", True),
    ("", "The floor came to €12.40 in the last Eval.", True),
    ("about 3 times the most one run spent in the last Eval's", "report (replays 0.38 and 0.42, desk 0.23)", True),
    ("", "The caps are about 3 times what a run spent; the ceiling is US$30.75.", False),
    ("", "Costs: none, nothing runs.", False),
    ("Spent nothing.", "Bumps Go to 1.22.10 and the action to v4.10.", False),
    ("// two door cases at 2 (about 3 times what one run spent).", "{3, (2 + 4.25 + 4) * 3},", False),
    ("The caps are about 3 times what one run of each spent:", "- the replay: 3 → 1.25;", False),
    ("", "Every suite comes to US$68 at most.", False),
    ("", "The run cost US$1.42.", True),
    ("", "US$1.42 spent on the floor.", True),
    ("", "Each run spent less than its US$4.25 cap.", False),
    ("", "The measured p95 is 1.42 against 1.38 on main.", False),
    ("", "The measured run: US$1.42.", True),
    ("", "The model costs US$2.00 per million input tokens.", False),
    ("", "- **Cost:** its three runs at US$3 raise the ceiling to US$77.", False),
]
wrong = [p for p in PLANTED if named(p[0], p[1]) != p[2]]
wrong += [("(text)", l, f) for b, l, f in TEXT_PLANTED if named("", l, in_text=True, before=b) != f]
if wrong:
    print("The public-text check itself is broken: these planted lines came out wrong:")
    print("\n".join(f"{p}: {l} (should {'fail' if f else 'pass'})" for p, l, f in wrong))
    sys.exit(2)

if sys.argv[1:2] == ["--text"]:
    lines = os.environ.get("PUBLIC_TEXT_IN", "").splitlines()
    found = [f"line {n}: {line.strip()[:160]}"
             for n, line in enumerate(lines, 1) if named("", line, in_text=True, before=lines[n - 2] if n > 1 else "")]
    if found:
        print("This pull request's text names a thread, a lane, a manager, a dated rule, a coding session's link or a measured spend; say what changed and why (for a spend, say where the figure sits, never the figure):")
        print("\n".join(found))
        sys.exit(1)
    print(f"Public text: clean ({len(PLANTED) + len(TEXT_PLANTED)} planted lines checked first)")
    sys.exit(0)

files = subprocess.run(["git", "ls-files", "-z"], capture_output=True, check=True).stdout
found = []
for path in files.decode().split("\0"):
    if not path or path == SELF:
        continue
    try:
        text = open(path, encoding="utf-8").read()
    except (UnicodeDecodeError, IsADirectoryError, FileNotFoundError):
        continue  # binary, a submodule or gone: no words to read
    lines = text.splitlines()
    found += [f"{path}:{n}: {line.strip()[:160]}"
              for n, line in enumerate(lines, 1) if named(path, line, before=lines[n - 2] if n > 1 else "")]
if found:
    print("Public text names a thread, a lane, a manager, a dated rule, a coding session's link or a measured spend; say the rule itself:")
    print("\n".join(found))
    sys.exit(1)
print(f"Public text: clean ({len(PLANTED) + len(TEXT_PLANTED)} planted lines checked first)")
PY
