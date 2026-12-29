"""Exercise the offline summary at its stdin/stdout boundary."""

import json
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest


SCRIPT = Path(__file__).with_name("review-quality.py")
SECRET = "private-fixture-value"


def record(status, routes=None):
    return {"service": SECRET, "ai_status": status,
            "discovery": {"routes": [] if routes is None else routes}}


def reviewed(status=None):
    review = {"primary": SECRET}
    if status is not None:
        review["assessment"] = {"status": status}
    return {"rca": {"review": review}}


def encode(*records):
    return b"".join(json.dumps(item).encode() + b"\n" for item in records)


def run_cli(data, *args):
    return subprocess.run([sys.executable, SCRIPT, *args], input=data,
                          capture_output=True, timeout=10)


class ReviewQualityTest(unittest.TestCase):
    def summary(self, data):
        result = run_cli(data)
        self.assertEqual(result.returncode, 0)
        self.assertEqual(result.stderr, b"")
        self.assertNotIn(SECRET.encode(), result.stdout)
        return json.loads(result.stdout)

    def test_mixed_discovery_rounds(self):
        data = encode(
            record("selected", [{}, {"rca": {}}, reviewed("aligned")]),
            record("selected", [reviewed("disagrees")]),
            record("selected", [reviewed("aligned")]),
            record("selected", [reviewed("inconclusive")]),
            record("selected", [reviewed()]),
            record("fallback"), record("disabled"), record("budget"),
            record("skipped"), record("skipped"),
        )
        self.assertEqual(self.summary(data.rstrip()), {
            "records": 10,
            "ai_status": {"selected": 5, "fallback": 1, "disabled": 1,
                          "skipped": 2, "budget": 1},
            "assessment": {"aligned": 2, "disagrees": 1, "inconclusive": 2},
            "evaluable": 3, "agreement": 2 / 3,
        })

    def test_repair_accounting(self):
        selected = record("selected", [reviewed("aligned")])
        result = self.summary(encode(
            selected, dict(selected, ai_repair={"status": "recovered"}),
            *(dict(record("fallback"), ai_repair={"status": status})
              for status in ["failed", "cancelled", "budget"]),
        ))
        self.assertEqual(result["first_pass_selected"], 1)
        self.assertEqual(result["repair"], {
            "failed": 1, "recovered": 1, "cancelled": 1, "budget": 1,
        })
        self.reject(encode(dict(selected, ai_repair={"status": "failed"})))
        self.reject(encode(dict(record("fallback"), ai_repair={"status": SECRET})))

    def test_no_denominator(self):
        for data in [b"", encode(record("fallback")),
                     encode(record("selected", [reviewed()]),
                            record("selected", [reviewed("inconclusive")]))]:
            result = self.summary(data)
            self.assertEqual(result["evaluable"], 0)
            self.assertIsNone(result["agreement"])

    def reject(self, data):
        result = run_cli(encode(record("disabled")) + data)
        self.assertEqual(result.returncode, 1)
        self.assertEqual(result.stdout, b"")
        self.assertEqual(result.stderr, b"invalid discovery monitor JSONL\n")

    def test_invalid_or_ambiguous_records(self):
        for item in [
            None, [], {"ai_status": "disabled"}, record(SECRET), record([]),
            record("disabled", {}), record("skipped", [None]),
            record("budget", [{"rca": []}]), record("selected"),
            record("selected", [reviewed(), reviewed("aligned")]),
            record("fallback", [reviewed("aligned")]),
            record("selected", [reviewed(SECRET)]),
            record("selected", [{"rca": {"review": None}}]),
            record("selected", [{"rca": {"review": {"assessment": {}}}}]),
        ]:
            with self.subTest(item=item):
                self.reject(encode(item))

    def test_bad_json_never_echoes_input(self):
        for data in [b"\n", SECRET.encode(), b"\xff", b"[" * 2000,
                     encode(dict(record("disabled"), sample=float("nan"))),
                     b'{"ai_status":"private-fixture-value",' + encode(record("disabled"))[1:]]:
            self.reject(data)

    def test_line_bound_includes_newline(self):
        row = encode(record("disabled"))
        limit = b" " * ((1 << 20) - len(row)) + row
        self.assertEqual(self.summary(limit * 2)["records"], 2)
        self.reject(b" " + limit)

    def test_arguments_are_rejected_without_echo(self):
        result = run_cli(b"", SECRET)
        self.assertEqual(result.returncode, 2)
        self.assertEqual(result.stdout, b"")
        self.assertNotIn(SECRET.encode(), result.stderr)


def usage(prompt, completion):
    return dict(prompt_tokens=prompt, completion_tokens=completion, total_tokens=prompt+completion)


class ReviewCostTest(unittest.TestCase):
    def compare(self, before, after, invalid=False):
        with tempfile.TemporaryDirectory() as folder:
            paths = [Path(folder) / (SECRET + name) for name in ("before", "after")]
            for path, data in zip(paths, (before, after)):
                path.write_bytes(data)
            result = run_cli(b"", "--compare-cost", *paths)
        self.assertNotIn(SECRET.encode(), result.stdout + result.stderr)
        if invalid:
            self.assertEqual(result.returncode, 1)
            self.assertEqual(result.stdout, b"")
            return
        self.assertEqual(result.returncode, 0)
        self.assertEqual(result.stderr, b"")
        return json.loads(result.stdout)

    def test_costs_count_only_per_event_attempts(self):
        first = dict(record("selected", [reviewed()]), usage=usage(10, 5),
                     ai_budget={"attempts": 50, "total_tokens": 9999})
        fixed = dict(first, ai_attempts=2, usage=usage(9, 0),
                     ai_repair={"status": "recovered", "first_usage": usage(8, 2)})
        skipped = dict(record("skipped"), ai_attempts=0, ai_budget=first["ai_budget"])
        report = self.compare(encode(first, skipped), encode(fixed, skipped))
        self.assertEqual(report["before"]["requests"], 1)
        self.assertEqual(report["after"]["total_tokens"], 19)
        self.assertEqual(report["delta"], dict(requests=1, corrections=1, selected=0,
                         recovered=1, prompt_tokens=7, completion_tokens=-3, total_tokens=4))

    def test_blocked_and_failed_repairs(self):
        blocked = [dict(record("fallback"), usage=usage(5, 2), ai_repair={"status": status})
                   for status in ("budget", "cancelled")]
        failed = dict(record("fallback"), ai_attempts=2,
                      ai_repair={"status": "failed", "first_usage": usage(8, 2)})
        result = self.compare(encode(*blocked), encode(failed, dict(record("fallback"), ai_attempts=0)))
        self.assertEqual(result["before"]["total_tokens"], 14)
        self.assertEqual(result["before"]["corrections"], 0)
        self.assertEqual(result["after"]["unknown_usage_requests"], 1)
        self.assertEqual(result["after"]["total_tokens"], 10)
        self.assertEqual(result["after"]["corrections"], 1)
        self.assertIsNone(result["delta"])

    def test_partial_and_unpaired(self):
        old = encode(record("fallback"))
        new = encode(dict(record("fallback"), ai_attempts=1))
        result = self.compare(old, new)
        self.assertEqual(result["before"]["unknown_attempt_records"], 1)
        self.assertEqual(result["after"]["unknown_usage_requests"], 1)
        self.assertEqual(result["reason"], "incomplete_usage")
        for a, b in [(b"", b""), (new, new + new)]:
            report = self.compare(a, b)
            self.assertEqual(report["reason"], "unpaired_counts")
            self.assertIsNone(report["delta"])

    def test_reject_inconsistent_or_private_reports(self):
        row = dict(record("selected", [reviewed()]), usage=usage(1, 2))
        for bad in (dict(row, usage=usage(True, 1)), dict(row, usage=usage(1, -1)),
                    dict(row, usage=dict(usage(1, 2), total_tokens=10)),
                    dict(row, ai_attempts=0), dict(row, ai_attempts=True),
                    dict(row, ai_attempts=None), dict(record("skipped"), usage=usage(2, 0)),
                    dict(record("fallback"), ai_repair={"status": "budget", "first_usage": usage(2, 1)})):
            self.compare(encode(row), encode(row, bad), invalid=True)
        self.compare(encode(row), b'{"usage":1,"usage":2,' + encode(row)[1:], invalid=True)


if __name__ == "__main__":
    unittest.main()
