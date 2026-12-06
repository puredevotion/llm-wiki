#!/usr/bin/env python3
"""Load weekly feed JSON files into the KB through POST /api/v1/feeds/import.

Each file is one import payload (see docs/architecture/feeds.md). The endpoint is
idempotent, so re-running is safe. Defaults to a dry run that only validates and
prints what would be sent.

  scripts/load-feed-files.py DIR                      # dry run
  scripts/load-feed-files.py DIR --send --base https://kb.home.arpa \
      --ca ~/.claude/kbase-ca.crt --token-file ~/.kbase-agent-token

The token is read from a file (or $KBASE_TOKEN) and is never printed.
"""
import argparse
import glob
import json
import os
import ssl
import sys
import urllib.error
import urllib.request

MAX_TITLE, MAX_SUMMARY = 120, 300

# Same company, two spellings that name normalisation cannot know about
# (a group name versus its trading name). Applied to events and profiles before sending.
ALIASES = {
    "Unitree Robotics": "Unitree",
    "UBTECH Robotics": "UBTech",
    "Aukera Real Estate": "Aukera",
}


def clip(s, n):
    s = (s or "").strip()
    return s if len(s) <= n else s[: n - 1].rstrip() + "…"


def load(path):
    with open(path, encoding="utf-8") as fh:
        d = json.load(fh)
    for key in ("feed", "window", "events", "companies"):
        if key not in d:
            raise ValueError(f"missing {key!r}")
    for ev in d["events"]:
        ev["title"] = clip(ev.get("title"), MAX_TITLE)
        ev["summary"] = clip(ev.get("summary"), MAX_SUMMARY)
        for c in ev.get("companies", []):
            c["name"] = ALIASES.get(c["name"], c["name"])
        seen, dedup = set(), []
        for c in ev.get("companies", []):  # a rename can make two entries identical
            if (c["name"], c.get("role")) not in seen:
                seen.add((c["name"], c.get("role")))
                dedup.append(c)
        ev["companies"] = dedup
    merged = {}
    for c in d["companies"]:
        name = ALIASES.get(c["name"], c["name"])
        c = dict(c, name=name)
        if c.get("parent"):
            c["parent"] = ALIASES.get(c["parent"], c["parent"])
        cur = merged.setdefault(name, c)
        for k, v in c.items():  # keep the first non-empty value of every field
            if v and not cur.get(k):
                cur[k] = v
    d["companies"] = list(merged.values())
    return d


def post(base, token, ctx, payload):
    req = urllib.request.Request(
        base.rstrip("/") + "/api/v1/feeds/import",
        data=json.dumps(payload).encode("utf-8"),
        headers={"Content-Type": "application/json", "Authorization": "Bearer " + token},
        method="POST",
    )
    with urllib.request.urlopen(req, context=ctx, timeout=120) as resp:
        return json.load(resp)


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("dir")
    ap.add_argument("--send", action="store_true", help="actually POST (default: dry run)")
    ap.add_argument("--base", default="https://kb.home.arpa")
    ap.add_argument("--ca", default=os.path.expanduser("~/.claude/kbase-ca.crt"))
    ap.add_argument("--token-file", default=os.path.expanduser("~/.kbase-agent-token"))
    ap.add_argument("--only", help="substring filter on file name")
    args = ap.parse_args()

    files = sorted(glob.glob(os.path.join(args.dir, "*.json")))
    if args.only:
        files = [f for f in files if args.only in os.path.basename(f)]
    token = os.environ.get("KBASE_TOKEN", "")
    if args.send and not token:
        with open(args.token_file) as fh:
            token = fh.read().strip()
    ctx = ssl.create_default_context(cafile=args.ca) if args.send and args.base.startswith("https") else None

    totals = {"files": 0, "skipped_empty": 0, "events": 0, "failed": 0}
    for f in files:
        name = os.path.basename(f)
        try:
            d = load(f)
        except Exception as e:  # noqa: BLE001
            print(f"{name}: INVALID ({e})")
            totals["failed"] += 1
            continue
        if not d["events"]:
            print(f"{name}: no events, skipped (an empty file means incomplete research, not a quiet week)")
            totals["skipped_empty"] += 1
            continue
        totals["files"] += 1
        totals["events"] += len(d["events"])
        if not args.send:
            print(f"{name}: would send {len(d['events'])} events, {len(d['companies'])} companies to feed {d['feed']!r}")
            continue
        try:
            r = post(args.base, token, ctx, d)
            errs = r.get("errors") or []
            print(f"{name}: created_events={r.get('created_events')} unchanged={r.get('unchanged_events')} "
                  f"created_companies={r.get('created_companies')} updated_companies={r.get('updated_companies')} errors={len(errs)}")
            for e in errs[:5]:
                print("   -", e)
        except urllib.error.HTTPError as e:
            print(f"{name}: HTTP {e.code} {e.read()[:200]!r}")
            totals["failed"] += 1
        except Exception as e:  # noqa: BLE001
            print(f"{name}: ERROR {e}")
            totals["failed"] += 1
    print(totals)
    return 1 if totals["failed"] else 0


if __name__ == "__main__":
    sys.exit(main())
