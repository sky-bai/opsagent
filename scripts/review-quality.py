"""Summarize discovery monitor JSONL from stdin. Agreement is not accuracy."""

import json
import sys


MAX_LINE_BYTES = 1 << 20  # Including the newline, when present.
AI_STATES = ("selected", "fallback", "disabled", "skipped", "budget")
ASSESSMENTS = ("aligned", "disagrees", "inconclusive")


def unique_object(pairs):
    result = dict(pairs)
    if len(result) != len(pairs):
        raise ValueError
    return result


def reject_constant(_):
    # The standard decoder otherwise accepts NaN and Infinity.
    raise ValueError


def classify(record):
    status = record["ai_status"]
    routes = record["discovery"]["routes"]
    if status not in AI_STATES or not isinstance(routes, list):
        raise ValueError

    assessment = None
    for route in routes:
        if not isinstance(route, dict):
            raise ValueError
        rca = route.get("rca", {})
        if not isinstance(rca, dict):
            raise ValueError
        if "review" not in rca:
            continue
        review = rca["review"]
        if status != "selected" or assessment is not None or not isinstance(review, dict):
            raise ValueError
        # Older reviews have no assessment. Do not infer one from other fields.
        assessment = "inconclusive"
        if "assessment" in review:
            assessment = review["assessment"]["status"]
            if assessment not in ASSESSMENTS:
                raise ValueError
    if status == "selected" and assessment is None:
        raise ValueError
    return status, assessment


# Each additional local check requires one more model decision. Subtract
# those decisions before validating the original single-check outcomes.
PROBE_OUTCOMES = {
    "plan_unavailable": {("skipped", 0), ("budget", 0), ("fallback", 0), ("fallback", 1)},
    "model_stop": {("skipped", 1)},
    "insufficient_overlap": {("skipped", 1)},
    "reassessment_unavailable": {("budget", 1), ("fallback", 1), ("fallback", 2)},
    "model_abstained": {("skipped", 2)},
    "hypothesis_selected": {("selected", 2)},
}


def count_probe(record, status, probes, cost):
    probe = record["ai_probe"]
    attempts = record["ai_attempts"]
    if not isinstance(probe, dict) or type(attempts) is not int or "ai_repair" in record:
        raise ValueError
    reason = probe["stop_reason"]
    steps = probe.get("additional", [])
    if "additional" in probe:
        if not isinstance(steps, list) or not 1 <= len(steps) <= 2:
            raise ValueError
        if reason in ("model_stop", "plan_unavailable"):
            raise ValueError
        for index, step in enumerate(steps):
            if not isinstance(step, dict) or not all(
                    isinstance(step.get(k), str) and step[k] for k in ("tool", "evidence")):
                raise ValueError
            if reason == "insufficient_overlap" and index == len(steps) - 1:
                if "check" in step:
                    raise ValueError
            elif not isinstance(step.get("check"), dict):
                raise ValueError
    if (status, attempts - len(steps)) not in PROBE_OUTCOMES[reason]:
        raise ValueError
    if (not attempts and "usage" in record) or (attempts < 2 and "first_usage" in probe):
        raise ValueError
    middle = probe.get("intermediate_usage", [])
    if attempts <= 2:
        if "intermediate_usage" in probe:
            raise ValueError
    elif not isinstance(middle, list) or len(middle) != attempts - 2:
        raise ValueError
    probes[reason] += 1
    if cost is not None:
        cost["requests"] += attempts
        if attempts >= 2:
            add_usage(cost, probe, "first_usage")
        if attempts:
            add_usage(cost, record, "usage")
    for entry in middle:
        # A null slot preserves the position of a call with unknown usage.
        if entry is not None:
            add_tokens(cost, entry)
        elif cost is not None:
            cost["unknown_usage_requests"] += 1


def summarize(stream, cost=None):
    counts = dict.fromkeys(AI_STATES, 0)
    assessments = dict.fromkeys(ASSESSMENTS, 0)
    repairs = dict.fromkeys(("recovered", "failed", "budget", "cancelled"), 0)
    probes = dict.fromkeys(PROBE_OUTCOMES, 0)
    while True:
        line = stream.readline(MAX_LINE_BYTES + 1)
        if not line:
            break
        if len(line) > MAX_LINE_BYTES:
            raise ValueError
        record = json.loads(line.decode("utf-8"), object_pairs_hook=unique_object,
                            parse_constant=reject_constant)
        status, assessment = classify(record)
        outcome = None
        if "ai_repair" in record:
            outcome = record["ai_repair"]["status"]
            if outcome not in repairs or status != ("selected" if outcome == "recovered" else "fallback"):
                raise ValueError
            repairs[outcome] += 1
        if "ai_probe" in record:
            count_probe(record, status, probes, cost)
        elif cost is not None:
            add_cost(cost, record, status, outcome)
        counts[status] += 1
        if assessment is not None:
            assessments[assessment] += 1

    evaluable = assessments["aligned"] + assessments["disagrees"]
    result = {
        "records": sum(counts.values()),
        "ai_status": counts,
        "assessment": assessments,
        "evaluable": evaluable,
        "agreement": assessments["aligned"] / evaluable if evaluable else None,
    }
    if any(repairs.values()):
        result["repair"] = repairs
    if any(probes.values()):
        result["probe"] = probes
    if "repair" in result or "probe" in result:
        result["first_pass_selected"] = (counts["selected"] - repairs["recovered"]
                                         - probes["hypothesis_selected"])
    return result


def token_counts(usage):
    if not isinstance(usage, dict):
        raise ValueError
    values = [usage[key] for key in TOKEN_FIELDS]
    if any(type(n) is not int or n < 0 or n > (1 << 63) - 1 for n in values):
        raise ValueError
    if not values[0] or sum(values[:2]) != values[2]:
        raise ValueError
    return values


TOKEN_FIELDS = ("prompt_tokens", "completion_tokens", "total_tokens")


def add_cost(cost, record, status, outcome):
    # ai_budget is a process snapshot. It can appear on many reports.
    repaired = outcome in ("recovered", "failed")
    first = record.get("ai_repair", {})
    if "first_usage" in first and not repaired:
        raise ValueError
    attempts = record.get("ai_attempts")
    if "ai_attempts" in record and type(attempts) is not int:
        raise ValueError
    if repaired:
        expected = 2
    elif outcome or status == "selected":
        expected = 1
    elif status == "fallback":
        # Older fallback reports cannot always distinguish local admission
        # failures from an HTTP failure without usage (e.g. auth).
        if attempts is None and "usage" not in record:
            cost["unknown_attempt_records"] += 1
            return
        expected = 1 if "usage" in record else attempts
        if expected not in (0, 1):
            raise ValueError
    else:
        expected = 0
    if attempts is not None and attempts != expected:
        raise ValueError
    if not expected and "usage" in record:
        raise ValueError

    cost["requests"] += expected
    cost["corrections"] += int(repaired)
    if repaired:
        add_usage(cost, first, "first_usage")
    if expected:
        add_usage(cost, record, "usage")


def add_usage(cost, report, key):
    if key not in report:
        cost["unknown_usage_requests"] += 1
        return
    add_tokens(cost, report[key])


def add_tokens(cost, usage):
    counts = token_counts(usage)
    if cost is not None:
        for field, value in zip(TOKEN_FIELDS, counts):
            cost[field] += value


def cost_summary(path):
    cost = dict.fromkeys(("requests", "corrections", "unknown_attempt_records",
                          "unknown_usage_requests", *TOKEN_FIELDS), 0)
    with open(path, "rb") as stream:
        quality = summarize(stream, cost)
    cost["records"] = quality["records"]
    cost["selected"] = quality["ai_status"]["selected"]
    cost["recovered"] = quality.get("repair", {}).get("recovered", 0)
    return cost


def compare_cost(before_path, after_path):
    before, after = cost_summary(before_path), cost_summary(after_path)
    result = {"before": before, "after": after, "delta": None}
    if not before["records"] or before["records"] != after["records"]:
        result["reason"] = "unpaired_counts"
    elif any(group["unknown_attempt_records"] or group["unknown_usage_requests"]
             for group in (before, after)):
        result["reason"] = "incomplete_usage"
    else:
        result["delta"] = {k: after[k] - before[k] for k in
                           ("requests", "corrections", "selected", "recovered", *TOKEN_FIELDS)}
    return result


def main():
    compare = len(sys.argv) == 4 and sys.argv[1] == "--compare-cost"
    if len(sys.argv) != 1 and not compare:
        print("usage: python3 scripts/review-quality.py < discovery.jsonl\n"
              "       python3 scripts/review-quality.py --compare-cost BEFORE.jsonl AFTER.jsonl",
              file=sys.stderr)
        return 2
    try:
        result = compare_cost(*sys.argv[2:]) if compare else summarize(sys.stdin.buffer)
    except (ValueError, KeyError, TypeError, RecursionError, OSError):
        # Exception text may include private values. Never emit a partial summary.
        print("invalid discovery monitor JSONL", file=sys.stderr)
        return 1
    print(json.dumps(result))
    return 0


if __name__ == "__main__":
    sys.exit(main())
