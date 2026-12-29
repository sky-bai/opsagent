#!/usr/bin/env python3
"""Compare anonymous trigger counts and simulated notifications without delivery."""

import argparse
from collections import defaultdict
import datetime as dt
import json
import os
from pathlib import Path
import stat
import subprocess
import sys
import tempfile

LIMIT = 8 << 20
ACTIONS = ("opened", "escalated", "recovered")
STATES = ("quiet", "cooldown", "daily_limit", "would_send")


def require(condition):
    if not condition:
        raise ValueError()


def instant(text):
    stamp = dt.datetime.fromisoformat(text[:-1] + "+00:00" if text.endswith("Z") else text)
    require(stamp.tzinfo is not None and not (stamp.second or stamp.microsecond))
    return stamp.astimezone(dt.timezone.utc)


def iso(t):
    return t.isoformat().replace("+00:00", "Z")


def snapshot(path):
    info = path.lstat()
    require(stat.S_ISREG(info.st_mode) and info.st_size <= LIMIT)
    with path.open("rb") as src:
        opened = os.fstat(src.fileno())
        require(os.path.samestat(info, opened) and stat.S_ISREG(opened.st_mode))
        raw = src.read(LIMIT + 1)
        after = os.fstat(src.fileno())
    require(len(raw) == opened.st_size == after.st_size and len(raw) <= LIMIT)
    require(opened.st_mtime_ns == after.st_mtime_ns)
    return raw


def preview(binary, path, investigate):
    argv = [str(binary), "fleet"]
    argv += ["investigate", "--review", "rules"] if investigate else ["--review", "off"]
    argv += ["--file", str(path), "--notify", "preview", "--format", "json"]
    proc = subprocess.run(argv, env={"LC_ALL": "C"}, stdin=subprocess.DEVNULL,
                          stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, timeout=30, check=True)
    return json.loads(proc.stdout)


def collapse(doc):
    # Each service window has a single exposure, repeated on every fingerprint.
    groups = defaultdict(dict)
    times = set()
    for row in doc["series"]:
        keys = groups[row["source"], row["service"]]
        points = keys.setdefault(row["fingerprint"], {})
        for p in row["windows"]:
            end = instant(p["end"])
            counts = dict(p, end=end)
            require(points.setdefault(end, counts) == counts)
            times.add(end)
    require(0 < len(groups) <= 256 and 0 < len(times) <= 288)
    totals = {}
    for key, patterns in groups.items():
        rows = totals[key] = {}
        windows = next(iter(patterns.values())).keys()
        require(all(p.keys() == windows for p in patterns.values()))
        for t in windows:
            exposure = {(p[t]["lines"], p[t]["labeled"]) for p in patterns.values()}
            require(len(exposure) == 1)
            lines, labeled = exposure.pop()
            errors = sum(p[t]["errors"] for p in patterns.values())
            require(errors <= labeled)
            rows[t] = dict(lines=lines, labeled=labeled, errors=errors)
    return totals, sorted(times)


def legacy_counts(binary, path, totals, times, minutes):
    # v0.16 requires at least two windows. The absent predecessor is unknown.
    step = dt.timedelta(minutes=minutes)
    opened = {}
    for t in times:
        services = []
        for i, pair in enumerate(sorted(totals)):
            rows = totals[pair]
            if t in rows:
                services.append(dict(service="s%d" % i, source="source",
                                     windows=[rows.get(t - step), rows[t]]))
        path.write_text(json.dumps(dict(schema=1, start=iso(t - step * 2),
                                        minutes=minutes, services=services)), encoding="utf-8")
        notice = preview(binary, path, False)["notification"]
        require(notice["status"] == "preview" and notice["recovered"] == 0)
        require(type(notice["opened"]) is int and 0 <= notice["opened"] <= len(services))
        opened[t] = notice["opened"]
    return opened


def measure(report, times):
    rows = {}
    for decision in report["decisions"]:
        t, status = instant(decision["end"]), decision["status"]
        require(t not in rows and status in STATES)
        counts = {k: decision[k] for k in ACTIONS}
        counts["truncated"] = decision["reasons"].get("truncated", 0)
        require(all(type(n) is int and n >= 0 for n in counts.values()))
        rows[t] = dict(status=status, **counts, eligible=0, eligible_pairs=0)
    require(sorted(rows) == times)
    pairs = defaultdict(set)
    for case in report["cases"]:
        episode = case["episode"]
        for step in episode["steps"]:
            if step["eligible"]:
                t = instant(step["end"])
                rows[t]["eligible"] += 1
                pairs[t].add((episode["source"], episode["service"]))
                rows[t]["eligible_pairs"] = len(pairs[t])
    simulated = [r for r in rows.values() if r["status"] == "would_send"]
    summary = dict(eligible=sum(r["eligible"] for r in rows.values()),
                   eligible_pairs=sum(r["eligible_pairs"] for r in rows.values()),
                   windows={status: sum(r["status"] == status for r in rows.values())
                            for status in STATES},
                   simulated={k: sum(r[k] for r in simulated) for k in ACTIONS},
                   truncated=sum(r["truncated"] for r in rows.values()))
    for k in ("model_requests", "known_tokens", "unknown_usage"):
        n = report["quality"][k]
        require(type(n) is int and n == 0)
        summary[k] = n
    return rows, summary


def compare(binary, legacy, source):
    raw = snapshot(source)
    with tempfile.TemporaryDirectory() as folder:
        path = Path(folder) / "input.json"
        path.write_bytes(raw)
        # Validate original bytes (including duplicate keys) with the Go parser.
        report = preview(binary, path, True)
        doc = json.loads(raw)
        totals, times = collapse(doc)
        minutes = doc["minutes"]
        require(type(minutes) is int and 1 <= minutes <= 60)
        new, summary = measure(report, times)
        old = legacy_counts(legacy or binary, path, totals, times, minutes)
        # Control for notification state using one synthetic pattern per pair.
        series = [dict(source=source, service=service, fingerprint="combined",
                       windows=[dict(end=iso(t), **points[t]) for t in sorted(points)])
                  for (source, service), points in sorted(totals.items())]
        path.write_text(json.dumps(dict(schema=1, minutes=minutes, series=series),
                                   separators=(",", ":")), encoding="utf-8")
        control, grouped = measure(preview(binary, path, True), times)
    require(all(old[t] == control[t]["eligible"] for t in times))
    return dict(schema=1, mode="offline_preview", minutes=minutes, pairs=len(totals),
                legacy=dict(separate_binary=legacy is not None, eligible=sum(old.values()),
                            stateful=False, model_requests=0, known_tokens=0, unknown_usage=0),
                service_replay=grouped, fingerprint_replay=summary,
                windows=[dict(offset_minutes=int((t - times[0]).total_seconds() // 60),
                              observed_pairs=sum(t in p for p in totals.values()),
                              legacy_candidates=old[t], service_replay=control[t],
                              fingerprint_replay=new[t]) for t in times])


class Arguments(argparse.ArgumentParser):
    def error(self, message):
        self.exit(2, "Invalid arguments. Use --help for options.\n")


def main():
    parser = Arguments(description=__doc__, allow_abbrev=False)
    parser.add_argument("--binary", type=Path, required=True)
    parser.add_argument("--legacy-binary", type=Path)
    parser.add_argument("--file", type=Path, required=True)
    args = parser.parse_args()
    try:
        result = compare(args.binary.resolve(), args.legacy_binary and args.legacy_binary.resolve(), args.file)
    except (OSError, subprocess.SubprocessError, TypeError, KeyError, ValueError,
            OverflowError, RuntimeError, AttributeError):
        sys.exit("Cannot compare. Check the local binaries and complete, disjoint window partitions.")
    print(json.dumps(result, sort_keys=True, separators=(",", ":")))


if __name__ == "__main__":
    main()
