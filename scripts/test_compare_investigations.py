"""Offline CLI regression checks. Build with cached dependencies or supply a binary."""

import copy
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[1]
SCRIPT = ROOT / "scripts/compare-investigations.py"
EXAMPLE = ROOT / "examples/fleet/investigate.json"
PRIVATE = "private-fixture"


class Replay(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        temp = tempfile.TemporaryDirectory()
        cls.addClassCleanup(temp.cleanup)
        cls.binary = os.environ.get("OPSAGENT_COMPARE_BINARY")
        if not cls.binary:
            cls.binary = str(Path(temp.name) / "opsagent")
            subprocess.run(["go", "build", "-mod=readonly", "-o", cls.binary, "./cmd/opsagent"],
                           cwd=ROOT, check=True, env=dict(os.environ, GOWORK="off",
                                                         GOTOOLCHAIN="local", GOPROXY="off"))

    def setUp(self):
        self.doc = json.loads(EXAMPLE.read_bytes())

    def run_cli(self, success=True, legacy=False):
        with tempfile.TemporaryDirectory() as folder:
            path = Path(folder) / PRIVATE
            path.write_text(json.dumps(self.doc), encoding="utf-8")
            args = [sys.executable, str(SCRIPT), "--binary", self.binary, "--file", str(path)]
            if legacy:
                args += ["--legacy-binary", self.binary]
            r = subprocess.run(args, capture_output=True, timeout=45,
                               env=dict(os.environ, OLLAMA_API_KEY=PRIVATE, OPSAGENT_NOTIFY_SECRET=PRIVATE))
        for value in (PRIVATE, "pattern-01", "2026-", "api", "billing", "store", "edge", "submit"):
            self.assertNotIn(value.encode(), r.stdout + r.stderr)
        if not success:
            self.assertNotEqual(r.returncode, 0)
            self.assertFalse(r.stdout)
            return
        self.assertEqual(r.returncode, 0, r.stderr)
        return json.loads(r.stdout)

    def test_control_and_preview(self):
        report = self.run_cli(legacy=True)
        self.assertTrue(report["legacy"]["separate_binary"])
        self.assertEqual(report["legacy"]["eligible"], 3)
        self.assertEqual(report["service_replay"]["simulated"]["opened"], 1)
        self.assertEqual(report["fingerprint_replay"]["simulated"],
                         {"opened": 2, "escalated": 1, "recovered": 1})
        for k in ("legacy", "service_replay", "fingerprint_replay"):
            self.assertEqual(report[k]["model_requests"], 0)
        self.assertEqual(report["windows"][-1]["offset_minutes"], 65)
        for w in report["windows"]:
            self.assertEqual(w["service_replay"]["eligible"], w["legacy_candidates"])

    def test_partition_and_duplicate(self):
        self.doc.pop("cases")
        a, b = self.doc["series"]
        for series in (a, b):
            series["windows"] = [dict(end="2026-01-01T00:05:00Z", lines=100, labeled=100, errors=10)]
        a["windows"].append(dict(a["windows"][0], end="2026-01-01T08:05:00+08:00"))
        report = self.run_cli()
        self.assertEqual(report["legacy"]["eligible"], 1)
        self.assertEqual(report["fingerprint_replay"]["eligible"], 0)
        a["windows"].pop()
        self.assertEqual(self.run_cli(), report)
        for series in (a, b):
            series["windows"][0]["errors"] = 20
        report = self.run_cli()
        self.assertEqual(report["fingerprint_replay"]["eligible"], 2)
        self.assertEqual(report["fingerprint_replay"]["eligible_pairs"], 1)

    def test_same_alias_other_source_and_gaps(self):
        self.doc.pop("cases")
        a, b = self.doc["series"]
        b["source"] = PRIVATE
        a["windows"] = [a["windows"][1]]
        b["windows"] = [b["windows"][0], b["windows"][-1]]
        report = self.run_cli()
        self.assertEqual(report["pairs"], 2)
        self.assertEqual([w["legacy_candidates"] for w in report["windows"]], [0, 1, 0])
        self.assertEqual(report["windows"][-1]["offset_minutes"], 65)
        b["windows"][1]["errors"] = 20
        b["windows"][1]["end"] = "2026-01-01T00:15:00Z"
        row = self.run_cli()["fingerprint_replay"]
        self.assertEqual(row["windows"]["cooldown"], 1)
        self.assertEqual(row["simulated"]["opened"], 1)

    def test_reject_nonmatching_exposure_incomplete_or_impossible_counts(self):
        self.doc.pop("cases")
        base = copy.deepcopy(self.doc)
        for field, value in (("labeled", 999), ("lines", 1001), ("errors", 999)):
            self.doc = copy.deepcopy(base)
            self.doc["series"][1]["windows"][1][field] = value
            self.run_cli(success=False)
        self.doc = base
        self.doc["series"][1]["windows"].pop()
        self.run_cli(success=False)
        self.doc[PRIVATE] = "extra"
        self.run_cli(success=False)


if __name__ == "__main__":
    unittest.main()
