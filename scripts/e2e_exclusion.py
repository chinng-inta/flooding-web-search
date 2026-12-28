"""除外リスト（ADR-0010）を、専用のDockerプロジェクトと実WebSocketで検証する。

構成は「要求元A → 公開ピアP → 配下S」。結果を持つのはSだけなので、どこで外れたかを区別できる。
イメージ・ネットワーク・volumeは今回だけの名前で作り、終了時に自分で作ったものだけを消す。
"""
import json
import os
from pathlib import Path
import subprocess
import time
import uuid

ROOT = Path(__file__).resolve().parents[1]
PROJECT = "fws-e2e-exclusion-" + uuid.uuid4().hex[:8]
IMAGE = PROJECT + ":local"
WORK = ROOT / ".tmp" / PROJECT
COMPOSE = ["docker", "compose", "-p", PROJECT, "-f", str(WORK / "compose.json")]
RELOAD_SECONDS = 40
EMPTY = "urls: []\n"
BAD = """urls:
  - url: https://good.test/one-page?b=2&a=1
    reason: 試験
    received_at: 2026-12-27
    reference: E2E-1
domains:
  - domain: bad.test
"""
CHECKS = []


def docker(*args, check=True):
    result = subprocess.run(list(args), cwd=ROOT, text=True, encoding="utf-8", stdout=subprocess.PIPE, stderr=subprocess.PIPE)
    if check and result.returncode:
        raise RuntimeError(f"{' '.join(args[-6:])}: {result.stderr[-2000:]}")
    return result


def compose(*args, check=True):
    return docker(*COMPOSE, *args, check=check)


def fws(node, *args):
    return json.loads(compose("exec", "-T", node, "fws", *args).stdout)


def search(query, *args):
    return fws("a", "search", "-q", query, *args)


def urls(response):
    return sorted(h["url"].removeprefix("https://") for h in response["hits"])


def passed(name):
    CHECKS.append(name)
    print("PASS: " + name, flush=True)


def wait_for(predicate, message, timeout=RELOAD_SECONDS):
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        try:
            if predicate():
                return
        except (RuntimeError, json.JSONDecodeError):
            pass
        time.sleep(0.5)
    raise AssertionError(message)


def write_list(node, text):
    """途中まで書いたファイルを読ませないよう、別名で書いて置き換える。"""
    path = WORK / node / "exclusion.yaml"
    temporary = path.with_suffix(".new")
    temporary.write_text(text, encoding="utf-8", newline="\n")
    for _ in range(50):
        try:
            os.replace(temporary, path)
            return
        except PermissionError:  # Windowsで読み取りと重なった場合
            time.sleep(0.1)
    raise AssertionError("一覧を置き換えられませんでした")


def reloads(node):
    return compose("logs", "--no-log-prefix", node).stdout.count("除外リストを再読み込み")


def apply(node, text):
    """稼働中の一覧を差し替え、再読み込みの記録が増えるまで待つ。"""
    before = reloads(node)
    write_list(node, text)
    wait_for(lambda: reloads(node) > before, f"{node}が一覧を再読み込みしませんでした")


def excluded_metric(node, stage):
    text = compose("exec", "-T", node, "fws", "metrics").stdout
    return sum(float(line.split()[-1]) for line in text.splitlines()
               if line.startswith("fws_excluded_hits_total{") and f'stage="{stage}"' in line)


def prepare():
    services = {}
    for name, public, serve, peers in (("p", True, False, []), ("s", False, True, ["p"]), ("a", False, False, ["p"])):
        (WORK / name).mkdir(parents=True)
        config = {"public": public, "serve": serve, "crawl": False, "listen": "0.0.0.0:8443", "api_listen": "127.0.0.1:8080",
                  "key_path": "/data/identity.key", "index_path": "/data/index-v3", "dictionary_file": "/dictionary/ipa.dict", "allow_insecure_ws": True,
                  "peers": [{"url": f"ws://{p}:8443/ws"} for p in peers], "exclusion": {"list_file": "/etc/fws/exclusion.yaml"},
                  "limits": {"max_result_hits": 2}}
        if public:
            config |= {"allow_unlisted_relays": True, "public_url": f"ws://{name}:8443/ws"}
        # JSONはYAMLとして読める。
        (WORK / name / "config.yaml").write_text(json.dumps(config), encoding="utf-8")
        write_list(name, EMPTY)
        services[name] = {"image": IMAGE, "init": True, "command": ["fwsd", "-config", "/etc/fws/config.yaml"], "networks": ["mesh"],
                          "volumes": [f"{(WORK / name).as_posix()}:/etc/fws:ro", f"{name}-data:/data", "dictionary:/dictionary:ro"]}
    # meshは外へ通信できないため、辞書は別に取得する。
    services["dictionary"] = {"image": IMAGE, "networks": ["default"], "command": ["fws", "dictionary", "-out", "/data/ipa.dict"], "volumes": ["dictionary:/data"]}
    records = [{"url": f"https://bad.test/{i}", "title": "stage-check"} for i in range(2)]
    records += [{"url": f"https://good.test/{i}", "title": "stage-check and more words"} for i in range(3)]
    records += [
        {"url": "http://WWW.bad.test:8080/x", "canonical_url": "https://good.test/claimed", "title": "stage-check"},
        {"url": "https://notbad.test/", "title": "stage-check and more words"},
        {"url": "http://good.test/one-page/?a=1&b=2&utm_source=x", "title": "stage-check"},
        {"url": "https://bad.test/only", "title": "only-bad-check"},
    ]
    records += [{"url": f"https://bad.test/fill/{i}", "title": "fill-check"} for i in range(30)]
    records += [{"url": f"https://good.test/fill/{i}", "title": "fill-check and more words"} for i in range(6)]
    (WORK / "s" / "seed.jsonl").write_text("".join(json.dumps(r) + "\n" for r in records), encoding="utf-8")
    # サブネットの割り当て表はdeploy/compose/compose.yamlのコメントにある。未指定にはしない。
    network = {"internal": True, "ipam": {"config": [{"subnet": "10.213.0.0/24"}]}}
    (WORK / "compose.json").write_text(json.dumps({"services": services, "networks": {"mesh": network, "default": {"ipam": {"config": [{"subnet": "10.213.1.0/24"}]}}},
                                                  "volumes": {"dictionary": {}, **{n + "-data": {} for n in "psa"}}}), encoding="utf-8")
    return len(records)


ALL = sorted(["bad.test/0", "bad.test/1", "good.test/0", "good.test/1", "good.test/2", "http://WWW.bad.test:8080/x", "notbad.test/",
              "http://good.test/one-page/?a=1&b=2&utm_source=x"])
KEPT = ["good.test/0", "good.test/1", "good.test/2", "notbad.test/"]


def clean(response):
    return response["complete"] and not response["partial"] and response["missing_hits"] == 0


def main():
    started = time.monotonic()
    total = prepare()
    try:
        docker("docker", "build", "-q", "-t", IMAGE, ".")
        compose("run", "--rm", "dictionary")
        ingest = ("run", "--rm", "--no-deps", "-T", "s", "fws", "ingest", "-config", "/etc/fws/config.yaml", "-file", "/etc/fws/seed.jsonl")

        # 1. 投入：該当する文書だけを入れず、件数を返し、投入は成功する。
        write_list("s", BAD)
        result = json.loads(compose(*ingest).stdout)
        assert (result["records"], result["excluded"]) == (10, 35) and total == 45, result
        write_list("s", EMPTY)
        compose("up", "-d", *"psa")
        wait_for(lambda: fws("p", "status")["connections"] == 2, "ピア接続が完了しませんでした", 60)
        r = search("stage-check")
        assert urls(r) == KEPT and clean(r), r
        passed("ingest_skips_excluded_and_reports_count")

        # 除外を解除して投入し直し、以降は「投入済み」の状態で試す。
        compose("stop", "s")
        result = json.loads(compose(*ingest).stdout)
        assert (result["records"], result["excluded"]) == (total, 0), result
        compose("start", "s")
        wait_for(lambda: fws("p", "status")["connections"] == 2, "再接続が完了しませんでした", 60)
        r = search("stage-check")
        assert urls(r) == ALL and clean(r), r
        passed("empty_list_changes_nothing")
        boot = {n: docker("docker", "inspect", "-f", "{{.State.StartedAt}}", compose("ps", "-q", n).stdout.strip()).stdout for n in "psa"}

        # 2. 自分の索引：再起動なしで外れ、目録にも載らず、件数は次の候補で補う。
        apply("s", BAD)
        r = search("stage-check")
        assert urls(r) == KEPT and clean(r), r
        r = search("fill-check", "-top-k", "5")
        assert len(r["hits"]) == 5 and all("good.test" in h["url"] for h in r["hits"]) and clean(r), r
        r = search("only-bad-check")
        assert r["hits"] == [] and clean(r), r
        assert excluded_metric("s", "index") > 0
        passed("own_index_excluded_before_signing_and_refilled")
        apply("s", EMPTY)
        assert urls(search("stage-check")) == ALL
        passed("removing_entry_restores_results")

        # 3. 中継：先へ流さず、残りは検証を通る。減った分は欠落として要求元に見える。
        apply("p", BAD)
        r = search("stage-check")
        assert urls(r) == KEPT and r["missing_hits"] == 4 and r["partial"], r
        assert r["stats"].get("rejected", 0) == r["stats"].get("failed", 0) == 0, r
        r = search("only-bad-check")
        assert r["hits"] == [] and clean(r), r
        assert excluded_metric("p", "relay") == 5
        passed("relay_does_not_forward_excluded")
        apply("p", EMPTY)

        # 4. 統合：届いた後に外すので、欠落には数えない。
        apply("a", BAD)
        r = search("stage-check")
        assert urls(r) == KEPT and clean(r), r
        r = search("only-bad-check")
        assert r["hits"] == [] and clean(r), r
        assert excluded_metric("a", "merge") == 5
        passed("requester_hides_excluded_without_partial")

        # 壊れた一覧では直前の一覧を使い続け、直すと反映する。
        write_list("a", "domains:\n  - domain: https://bad.test/\n")
        failure = "除外リストの再読み込みに失敗"
        wait_for(lambda: failure in compose("logs", "--no-log-prefix", "a").stdout, "再読み込みの失敗がログに出ませんでした")
        assert urls(search("stage-check")) == KEPT
        apply("a", EMPTY)
        assert urls(search("stage-check")) == ALL
        passed("broken_list_keeps_last_good")

        # 直接つながる相手の記録に失敗が付かず、再起動もしていない。
        logs = compose("logs", "--no-log-prefix").stdout
        assert "bad.test" not in logs and "one-page" not in logs, "ログに除外対象が出ました"
        assert "invalid_signature" not in logs and "remote_incomplete" not in logs
        for n in "psa":
            now = docker("docker", "inspect", "-f", "{{.State.StartedAt}}", compose("ps", "-q", n).stdout.strip()).stdout
            assert now == boot[n], n
        compose("stop", "p")  # 正常終了時に記録を保存する
        standings = compose("run", "--rm", "--no-deps", "-T", "p", "cat", "/data/peer-standings.json").stdout
        records = json.loads(standings)["peers"].values()
        assert records and all(s["bad"] == 0 for s in records) and any(s["good"] > 0 for s in records), standings
        passed("no_restart_no_bad_standing_no_leak")

        # 起動時に読めない一覧では起動しない。
        write_list("p", "")
        result = compose("run", "--rm", "--no-deps", "-T", "p", check=False)
        assert result.returncode != 0 and "exclusion.list_file" in result.stderr, result
        passed("unreadable_list_prevents_startup")
        print(f"OK: {len(CHECKS)}項目 {time.monotonic() - started:.0f}秒", flush=True)
    except Exception:
        print(compose("logs", "--tail", "40", check=False).stdout)
        raise
    finally:
        if os.environ.get("FWS_E2E_KEEP") != "1":
            compose("down", "-v", "--remove-orphans", check=False)
            docker("docker", "image", "rm", IMAGE, check=False)


if __name__ == "__main__":
    main()
