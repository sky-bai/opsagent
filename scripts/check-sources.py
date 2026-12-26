"""GitHub-hosted CI only. Write synthetic fixtures to new, disposable containers."""
import json
import os
import subprocess
import sys
import time
from contextlib import contextmanager

import pika


def docker(*args):
    return subprocess.check_output(["docker", *args], text=True).strip()


@contextmanager
def fixture(image, ports, *args):
    publish = [f"--publish=127.0.0.1::{p}" for p in ports]
    cid = docker("run", "--detach", "--rm", *publish, *args, image)
    try:
        yield cid, [docker("port", cid, str(p)) for p in ports]
    finally:
        docker("rm", "-fv", cid)


def sample(source, addr, **settings):
    env = {"OPSAGENT_" + source.upper() + "_" + k: v
           for k, v in dict(ADDR=addr, **settings).items()}
    args = [sys.argv[1], "sample", "--live", "--plain-loopback",
            "--source", source, "--service", "ci-example"]
    return subprocess.Popen(args, stdout=subprocess.PIPE, text=True, env=env)


def metrics(process):
    out, _ = process.communicate(timeout=30)
    assert process.returncode == 0
    data = json.loads(out)
    assert set(data) == {"source", "service", "start", "end", "metrics"}
    print(data, flush=True)
    return data["metrics"]


def mysql():
    image = "mysql:8.4@sha256:40cbe63f35f4ebcf8261d4bf3eceabce8a7d0043fef38b36315206a0c91a60ea"
    with fixture(image, [3306], "-e", "MYSQL_ROOT_PASSWORD=fixture") as (cid, addrs):
        cmd = ["exec", "-e", "MYSQL_PWD=fixture", cid, "mysql",
               "-h127.0.0.1", "-uroot", "-Nse"]
        for _ in range(60):
            if subprocess.run(["docker", *cmd, "SELECT 1"], capture_output=True).returncode == 0:
                break
            time.sleep(1)
        docker(*cmd, "CREATE USER 'observer'@'%' IDENTIFIED BY 'fixture';"
               "GRANT PROCESS ON *.* TO 'observer'@'%';"
               "CREATE DATABASE lab;CREATE TABLE lab.t(id INT PRIMARY KEY, v INT);"
               "INSERT INTO lab.t VALUES(1,1)")
        update = "BEGIN;UPDATE lab.t SET v=2 WHERE id=1;"
        docker("exec", "-d", *cmd[1:], update + "SELECT SLEEP(15);ROLLBACK")
        time.sleep(1)
        docker("exec", "-d", *cmd[1:], update + "ROLLBACK")
        time.sleep(3)
        m = metrics(sample("mysql", addrs[0], USER="observer", PASSWORD="fixture"))
        assert m["lock_waiters"] == 1 and m["max_lock_wait_ms"] >= 1000
        event = json.loads(subprocess.check_output([
            sys.argv[1], "monitor", "--live", "--plain-loopback", "--once",
            "--service", "ci-example", "--sources", "mysql"],
            env={"OPSAGENT_MYSQL_ADDR": addrs[0], "OPSAGENT_MYSQL_USER": "observer",
                 "OPSAGENT_MYSQL_PASSWORD": "fixture"}))
        assert event["status"] == "alert" and event["changed"]
        assert event["findings"][0]["sources"] == ["mysql"]
        assert event["ai_status"] == event["notify_status"] == "disabled"
        print("Live monitor detected a blocked transaction", flush=True)


def redis():
    image = "redis:7-alpine@sha256:7f7d30b7fdd09467bac58198a1f166dd69789d348d4fe859cccb20e0cf287fbe"
    with fixture(image, [6379]) as (cid, addrs):
        cmd = ["exec", cid, "redis-cli"]
        for _ in range(20):
            if subprocess.run(["docker", *cmd, "PING"], capture_output=True).stdout.strip() == b"PONG":
                break
            time.sleep(0.5)
        assert docker(*cmd, "CONFIG", "SET", "maxmemory", "64mb") == "OK"
        assert docker(*cmd, "SET", "present", "test") == "OK"
        process = sample("redis", addrs[0])
        time.sleep(0.3)
        docker(*cmd, "MGET", "present", "missing", "missing", "missing")
        assert metrics(process)["hit_rate_pct"] == 25


def rabbitmq():
    image = "rabbitmq:4-management@sha256:55a4d0c7057da93a9888eaba861745a673c863b6fd161e2bb01f0de4802c1df5"
    with fixture(image, [5672, 15672], "-e", "RABBITMQ_DEFAULT_USER=fixture",
                 "-e", "RABBITMQ_DEFAULT_PASS=fixture") as (_, addrs):
        connection = pika.BlockingConnection(pika.ConnectionParameters(
            host="127.0.0.1", port=int(addrs[0].split(":")[1]),
            credentials=pika.PlainCredentials("fixture", "fixture"),
            connection_attempts=40, retry_delay=1))
        ch = connection.channel()
        ch.queue_declare(queue="events", durable=True)
        ch.confirm_delivery()
        ch.basic_publish("", "events", b"fixture")
        method, _, _ = ch.basic_get("events", auto_ack=False)
        ch.basic_ack(method.delivery_tag)
        # Wait for the management plugin to expose publish and ack counters.
        time.sleep(12)
        process = sample("rabbitmq", addrs[1], USER="fixture", PASSWORD="fixture", QUEUE="events")
        time.sleep(1)
        for _ in range(30):
            ch.basic_publish("", "events", b"fixture")
        m = metrics(process)
        assert m["previous_lag"] == 0 and m["lag"] == 30
        assert m["in_per_s"] > m["out_per_s"] == 0
        connection.close()


if __name__ == "__main__":
    if os.getenv("GITHUB_ACTIONS") != "true" or os.getenv("FIXTURE_RUNNER") != "github-hosted":
        sys.exit("These disposable services require a GitHub-hosted runner.")
    mysql()
    redis()
    rabbitmq()
