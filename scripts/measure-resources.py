"""Measure a prebuilt OpsAgent with Python 3.8+ on macOS or Linux (GNU time)."""
import json
import os
import signal
import sys
import tempfile
import time
from functools import partial
from statistics import median


REPEATS = 5
ROUNDS = 4
DEMO = ("alert", "alert", "incomplete", "recovered")
CRI_LINE = (b'2026-01-08T09:30:00Z stdout F {"service":"labels","method":"GET",'
            b'"route":"/labels/:id","duration_ms":100,"status":200,"outcome":"success"}\n')


def write_log(path, rows, timestamp):
    event = {"time": timestamp, "service": "labels", "status": 200, "outcome": "success"}
    line = json.dumps(event, separators=(",", ":")) + "\n"
    with open(path, "w", encoding="utf-8") as log:
        for _ in range(rows):
            log.write(line)


def check_round(event, index, rows):
    if event["ai_status"] != "disabled" or event["notify_status"] != "disabled":
        raise ValueError
    if rows:
        if event["status"] != "ok" or event["samples"][0]["metrics"]["success"] != rows:
            raise ValueError
    elif event["status"] != DEMO[index % len(DEMO)]:
        raise ValueError


def measure_tail(binary, directory):
    path = os.path.join(directory, "container.log")
    checkpoint = os.path.join(directory, "checkpoint.cursor")
    start = 0
    with open(path, "wb") as log:
        log.write(CRI_LINE * 10000)
        log.flush()

        def check_tail(event, index):
            nonlocal start
            end = log.tell()
            if (index >= ROUNDS or event["source"] != "cri"
                    or event["result"]["matched"] != (10000 if index == 0 else 100)
                    or event["start_offset"] != start or event["end_offset"] != end
                    or event.get("gap", "") != ""
                    or event["more"] is not False or event["partial"] is not False):
                raise ValueError
            start = end
            if index + 1 < ROUNDS:
                log.write(CRI_LINE * 100)
                log.flush()

        return measure([binary, "tail", "--source", "cri", "--file", path,
                        "--service", "labels", "--checkpoint", checkpoint,
                        "--every", "5s", "--max-bytes", "4194304"], on_round=check_tail)


def timeout(signum, frame):
    raise TimeoutError


def measure(argv, rows=0, on_round=None):
    case = f"{argv[1]} ({rows} rows)" if rows else argv[1]
    if argv[1] == "monitor":
        on_round = partial(check_round, rows=rows)
    try:
        return run(argv, rows, on_round)
    except TimeoutError:
        sys.exit(f"{case} exceeded the 30-second per-process timeout")
    except (ValueError, LookupError, TypeError):
        sys.exit(f"Unexpected OpsAgent output for {case}")


def run(argv, rows, on_round):
    # Linux can carry the Python launcher's high-water mark across exec.
    # GNU time forks from a small process and reports its own child's peak.
    # The elapsed and CPU times include the small cost of the Linux wrapper.
    if sys.platform == "linux":
        with tempfile.TemporaryDirectory() as directory:
            peak = os.path.join(directory, "rss")
            command = ["/usr/bin/time", "-f", "%M", "-o", peak, *argv]
            return collect(command, rows, argv[1], peak, on_round)
    return collect(argv, rows, argv[1], None, on_round)


def collect(argv, rows, mode, peak, on_round):
    rounds = 0
    read_fd, write_fd = os.pipe()
    with os.fdopen(read_fd, "rb") as output, os.fdopen(write_fd, "wb") as writer:
        actions = [(os.POSIX_SPAWN_DUP2, write_fd, 1),
                   (os.POSIX_SPAWN_OPEN, 2, os.devnull, os.O_WRONLY, 0)]
        start = time.perf_counter()
        pid = os.posix_spawn(argv[0], argv, {}, file_actions=actions, setpgroup=0)
        try:
            writer.close()
            signal.alarm(30)
            if on_round:
                for line in output:
                    on_round(json.loads(line), rounds)
                    rounds += 1
                    if rounds == ROUNDS:
                        # GNU time ignores SIGINT while waiting. OpsAgent
                        # handles it by cancelling the current loop.
                        os.killpg(pid, signal.SIGINT)
            else:
                data = output.read()
            _, status, usage = os.wait4(pid, 0)
            elapsed = time.perf_counter() - start
        except BaseException:
            os.killpg(pid, signal.SIGKILL)
            os.waitpid(pid, 0)
            raise
        finally:
            signal.alarm(0)

    if os.WIFSIGNALED(status):
        sys.exit(f"{mode} killed by signal {os.WTERMSIG(status)}")
    if os.WEXITSTATUS(status) != 0:
        sys.exit(f"{mode} exited with code {os.WEXITSTATUS(status)}")
    cpu = usage.ru_utime + usage.ru_stime
    if peak:
        with open(peak, encoding="ascii") as stats:
            rss = int(stats.read()) / 1024
    else:
        rss = usage.ru_maxrss / 1024 ** 2
    if rss <= 0:
        raise ValueError
    result = {"wall_ms": elapsed * 1000, "cpu_ms": cpu * 1000, "peak_rss_mib": rss}
    if on_round:
        if rounds < ROUNDS:
            raise ValueError
        result.update(rounds=rounds, cpu_one_core_pct=100 * cpu / elapsed)
        return {key: round(value, 4) for key, value in result.items()}

    report = json.loads(data)
    if rows:
        if report["matched"] != rows or report["success"] != rows:
            raise ValueError
    elif report["source"] != "模拟数据 slow" or report["service"] != "orders-api":
        raise ValueError
    return result


def repeat(argv, rows=0):
    measure(argv, rows)  # Warm up separately for each input.
    runs = [measure(argv, rows) for _ in range(REPEATS)]
    summary = {}
    for key in runs[0]:
        values = [run[key] for run in runs]
        summary[key] = {fn.__name__: round(fn(values), 4) for fn in (median, min, max)}
    return summary


def main(binary):
    signal.signal(signal.SIGALRM, timeout)
    cases = {"slow": repeat([binary, "-case", "slow", "-json"])}
    with tempfile.TemporaryDirectory() as directory:
        path = os.path.join(directory, "outcomes.jsonl")
        for rows in (1000, 10000):
            write_log(path, rows, "2026-01-08T09:30:00Z")
            cases[f"outcomes_{rows}"] = repeat([
                binary, "diagnose", "--source", "outcomes", "--service", "labels",
                "--file", path, "--json"], rows)
        demo = measure([binary, "monitor", "--demo", "--every", "5s"])
        timestamp = time.strftime("%Y-%m-%dT%H:%M:00Z", time.gmtime(time.time() - 120))
        write_log(path, 10000, timestamp)
        live = measure([binary, "monitor", "--live", "--service", "labels",
                        "--outcome-log", path, "--every", "5s"], 10000)
        tail = measure_tail(binary, directory)
    print(json.dumps({"warmups": 1, "repeats": REPEATS, "one_shot": cases,
                      "monitor_demo": demo, "monitor_outcomes_10000": live,
                      "tail_cri": tail}, indent=2))


if __name__ == "__main__":
    if len(sys.argv) != 2 or not os.path.isabs(sys.argv[1]) or sys.platform not in ("darwin", "linux"):
        sys.exit("Usage on macOS or Linux: python3 scripts/measure-resources.py /path/to/opsagent")
    try:
        main(sys.argv[1])
    except KeyboardInterrupt:
        sys.exit("Measurement interrupted")
    except OSError as error:
        sys.exit(f"Measurement failed (OS error {error.errno})")
