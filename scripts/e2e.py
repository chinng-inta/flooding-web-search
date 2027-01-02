"""独立したvolumeとCLI投入で、実WebSocketの5ノード・三角構成を検証する。"""
import json
import hashlib
import os
from pathlib import Path
import re
import subprocess
import time
import uuid

ROOT = Path(__file__).resolve().parents[1]
PROJECT = "fws-e2e-" + uuid.uuid4().hex[:12]
WORK = ROOT / ".tmp" / PROJECT
BASE = ["docker", "compose", "-p", PROJECT, "-f", str(ROOT / "deploy/compose/compose.yaml")]
COMPOSE = []
CHECKS = []


def compose(*args, extra=(), check=True):
    return subprocess.run(COMPOSE + list(extra) + list(args), cwd=ROOT, text=True,
                          encoding="utf-8", stdout=subprocess.PIPE, stderr=subprocess.PIPE, check=check)


def passed(name):
    CHECKS.append(name)
    print("PASS: " + name, flush=True)


def cli(node, *args):
    return compose("exec", "-T", node, "fws", *args).stdout


def wait_listening(node, port):
    deadline = time.monotonic() + 30
    while time.monotonic() < deadline:
        if compose("exec", "-T", node, "nc", "-z", "127.0.0.1", str(port), check=False).returncode == 0:
            return
        time.sleep(0.2)
    raise AssertionError(f"{node}が受け付けを始めませんでした")


def wait_connected(expected):
    deadline = time.monotonic() + 90
    while time.monotonic() < deadline:
        try:
            statuses = {n: json.loads(cli(n, "status")) for n in expected}
            if all(statuses[n]["connections"] == k for n, k in expected.items()):
                return statuses
        except (subprocess.CalledProcessError, json.JSONDecodeError):
            pass
        time.sleep(0.5)
    raise AssertionError("ピア接続が完了しませんでした")


def wait_for(predicate, message, timeout=30):
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        if predicate():
            return
        time.sleep(0.1)
    raise AssertionError(message)


def started_at(service):
    container = compose("ps", "-q", service).stdout.strip()
    return json.loads(subprocess.run(["docker", "inspect", container], check=True, capture_output=True,
                                    text=True, encoding="utf-8").stdout)[0]["State"]["StartedAt"]


def search(node="a", *args, query="network-check"):
    return json.loads(cli(node, "search", "-q", query, *args))


def peers(response):
    return {source["peer_id"] for hit in response["hits"] for source in hit["sources"]}


def source_digest():
    files = [*ROOT.glob("cmd/**/*.go"), *ROOT.glob("internal/**/*.go"), ROOT / "go.mod", ROOT / "go.sum", ROOT / "Dockerfile", Path(__file__), *ROOT.glob("deploy/compose/*.yaml"), *ROOT.glob("testdata/*.jsonl")]
    digest = hashlib.sha256()
    for path in sorted(files):
        digest.update(path.relative_to(ROOT).as_posix().encode())
        digest.update(path.read_bytes())
    return digest.hexdigest()


def samples(text, name):
    values = []
    for line in text.splitlines():
        if line.startswith(name + " "):
            values.append(float(line.split()[-1]))
    return sum(values)


def prepare():
    global COMPOSE
    WORK.mkdir(parents=True)
    services = {}
    for name in "pqabc":
        cfg = (ROOT / f"deploy/compose/{name}.yaml").read_text(encoding="utf-8")
        cfg = "\n".join(line for line in cfg.splitlines() if not line.startswith("seed_file:")) + "\n"
        # ワイヤの受信上限も同じ設定なので、参加する全ピアで1-hit/frameを揃える。
        cfg += "limits:\n  max_result_hits: 1\n"
        (WORK / f"{name}.yaml").write_text(cfg, encoding="utf-8")
        records = [json.loads(line) for line in (ROOT / f"testdata/{name}.jsonl").read_text(encoding="utf-8").splitlines()]
        records.extend([
            {"url": f"https://{name}.test/english", "title": "English mixed-language-check", "lang": "en"},
            {"url": f"https://{name}.test/unclassified", "title": "Unclassified mixed-language-check"},
            {"url": f"https://shared.test/item/?utm_source={name}#fragment", "title": "Shared dedup-check", "lang": "en"},
            {"url": f"https://shared.test/amp-{name}", "canonical_url": "https://shared.test/canonical", "title": "Canonical canonical-check regional-language-check", "lang": "en-US"},
        ])
        if name == "q":
            records.extend({"url": f"https://q.test/burst/{i}", "title": "burst-check", "lang": "en",
                            "description": "x" * 8192} for i in range(24))
        (WORK / f"{name}.jsonl").write_text("\n".join(json.dumps(r, ensure_ascii=False) for r in records)+"\n", encoding="utf-8")
        services[name] = {"volumes": [f"{(WORK / (name+'.yaml')).as_posix()}:/etc/fws/{name}.yaml:ro",
                                       f"{(WORK / (name+'.jsonl')).as_posix()}:/seed.jsonl:ro"]}
    cfg = (WORK / "c.yaml").read_text(encoding="utf-8").replace("serve: true", "serve: false")
    (WORK / "c-private.yaml").write_text(cfg, encoding="utf-8")
    services["c"]["volumes"].append(f"{(WORK / 'c-private.yaml').as_posix()}:/etc/fws/c-private.yaml:ro")
    override = WORK / "test.json"
    override.write_text(json.dumps({"services": services}), encoding="utf-8")
    COMPOSE = BASE + ["-f", str(override)]


def proxy_e2e():
    global COMPOSE
    # 専用の内部originネットワークと、実nginxのTLS終端を使用する。
    certs = WORK / "certs"
    certs.mkdir()
    owner = ["--user", f"{os.getuid()}:{os.getgid()}"] if hasattr(os, "getuid") else []
    subprocess.run(["docker", "run", "--rm", *owner, "--mount", f"type=bind,source={certs},target=/certs",
                    "-w", "/certs", "golang:1.25-bookworm", "openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes",
                    "-keyout", "edge.key", "-out", "edge.crt", "-days", "1", "-subj", "/CN=proxy-edge",
                    "-addext", "subjectAltName=DNS:proxy-edge", "-addext", "basicConstraints=critical,CA:TRUE"],
                   check=True, stdout=subprocess.PIPE, stderr=subprocess.PIPE)
    nginx = """server {
 listen 443 ssl;
 server_name proxy-edge;
 ssl_certificate /certs/edge.crt;
 ssl_certificate_key /certs/edge.key;
 location = /ws {
  proxy_pass http://proxy-origin:8443;
  proxy_http_version 1.1;
  proxy_set_header Upgrade $http_upgrade;
  proxy_set_header Connection "upgrade";
  proxy_set_header Host $host;
  proxy_set_header X-Forwarded-For $remote_addr;
  proxy_read_timeout 60s;
 }
}
"""
    (WORK / "nginx.conf").write_text(nginx, encoding="utf-8")
    origin = """public: true
serve: true
crawl: false
auth_mode: trusted_proxy
listen: 0.0.0.0:8443
proxy_allow_wildcard: true
public_url: wss://proxy-edge/ws
api_listen: 127.0.0.1:8080
key_path: /data/identity.key
index_path: /data/index-v3
dictionary_file: /dictionary/ipa.dict
trusted_proxies:
  - 127.0.0.1/32
proxy_client_ip_header: X-Forwarded-For
"""
    client = """public: false
serve: false
crawl: false
api_listen: 127.0.0.1:8080
key_path: /data/identity.key
index_path: /data/index-v3
dictionary_file: /dictionary/ipa.dict
"""
    (WORK / "proxy-seed.jsonl").write_text(json.dumps({"url":"https://proxy.test/amp", "canonical_url":"https://proxy.test/canonical",
                                                         "title":"proxy-only-check", "lang":"en"})+"\n", encoding="utf-8")
    client += "allow_insecure_ws: true\nlimits:\n  reconnect_min: 200ms\n  reconnect_max: 2s\n"
    (WORK / "proxy-origin.yaml").write_text(origin, encoding="utf-8")
    (WORK / "proxy-client.yaml").write_text(client, encoding="utf-8")
    def mount(name, target):
        return f"{(WORK / name).as_posix()}:{target}:ro"
    services = {
        "proxy-origin": {"image":"fws-mvp:local", "init":True, "command":["fwsd","-config","/etc/fws/config.yaml"],
                         "networks":["proxy-backend"], "volumes":[mount("proxy-origin.yaml","/etc/fws/config.yaml"),mount("proxy-seed.jsonl","/seed.jsonl"),"proxy-origin-data:/data","dictionary:/dictionary:ro"]},
        "proxy-edge": {"image":"nginx:alpine", "networks":["mesh","proxy-backend"],
                       "volumes":[mount("nginx.conf","/etc/nginx/conf.d/default.conf"),mount("certs","/certs")]},
        "proxy-client": {"image":"fws-mvp:local", "init":True, "command":["fwsd","-config","/etc/fws/config.yaml"],
                         "networks":["mesh"], "environment":{"SSL_CERT_FILE":"/certs/edge.crt"},
                         "volumes":[mount("proxy-client.yaml","/etc/fws/config.yaml"),mount("certs/edge.crt","/certs/edge.crt"),"proxy-client-data:/data","dictionary:/dictionary:ro"]},
    }
    override = WORK / "proxy.json"
    override.write_text(json.dumps({"services":services,"networks":{"proxy-backend":{"internal":True}},
                                   "volumes":{"proxy-origin-data":{},"proxy-client-data":{}}}), encoding="utf-8")
    COMPOSE += ["-f", str(override)]
    compose("create", "proxy-origin", "proxy-edge", "proxy-client")
    # originはプロキシの単一IPだけを信頼する。内部網の別コンテナも信用しない。
    # nginxは起動時にoriginの名前を引けないと終了し、再起動でIPが変わり得るため、originを先に起動する。
    compose("up", "-d", "proxy-origin")
    compose("up", "-d", "proxy-edge")
    # nginxが名前を引く前にoriginを止めると、nginxは終了する。受け付けを始めるまで待つ。
    wait_listening("proxy-edge", 443)
    edge_container = compose("ps", "-q", "proxy-edge").stdout.strip()
    edge_ip = json.loads(subprocess.run(["docker", "inspect", edge_container], check=True, capture_output=True,
                                       text=True, encoding="utf-8").stdout)[0]["NetworkSettings"]["Networks"][PROJECT+"_proxy-backend"]["IPAddress"]
    origin = origin.replace("127.0.0.1/32", edge_ip+"/32")
    (WORK / "proxy-origin.yaml").write_text(origin, encoding="utf-8")
    compose("stop", "proxy-origin")
    key = compose("run","--rm","--no-deps","proxy-origin","fws","keygen","-out","/data/identity.key").stdout.strip()
    compose("run","--rm","--no-deps","proxy-origin","fws","ingest","-config","/etc/fws/config.yaml","-file","/seed.jsonl")
    client += f"peers:\n  - url: wss://proxy-edge/ws\n    peer_id: {key}\n    auth_mode: trusted_proxy\n  - url: ws://p:8443/ws\n"
    (WORK / "proxy-client.yaml").write_text(client, encoding="utf-8")
    compose("up","-d","proxy-origin","proxy-edge","proxy-client")
    wait_connected({"proxy-origin":1,"proxy-client":2})
    r = search("proxy-client",query="proxy-only-check")
    assert peers(r)=={key} and r["complete"] and not r["partial"], r
    assert len(r["hits"])==1 and r["hits"][0]["canonical_url"]=="https://proxy.test/canonical",r
    passed("nginx_wss_to_protected_ws_origin")
    # 信頼外origin直結と、偽装IPヘッダを実HTTPで拒否する。
    direct = subprocess.run(["docker","run","--rm","--network",PROJECT+"_proxy-backend",
                             "golang:1.25-bookworm","curl","-sS","-o","/dev/null","-w","%{http_code}",
                             "-H","X-Forwarded-For: 192.0.2.1","http://proxy-origin:8443/ws"],
                            check=True,capture_output=True,text=True,encoding="utf-8").stdout
    assert direct == "403", direct
    passed("proxy_origin_direct_spoof_rejected")
    # 接続先だけ別鍵へ一時切替。クライアントは固定pin・同一プロセスを維持する。
    client_started = started_at("proxy-client")
    compose("run","--rm","--no-deps","proxy-origin","fws","keygen","-out","/data/alternate.key")
    (WORK / "proxy-origin.yaml").write_text(origin.replace("/data/identity.key","/data/alternate.key"),encoding="utf-8")
    compose("restart","proxy-origin")
    wait_for(lambda: "peer_id_mismatch" in compose("logs","--no-log-prefix","proxy-client").stdout,
             "固定pinでの実際の拒否が確認できませんでした")
    wait_connected({"proxy-client":1})
    r=search("proxy-client")
    assert r["complete"] and r["hits"] and key not in peers(r),r
    assert started_at("proxy-client")==client_started
    passed("policy_refusal_keeps_other_connection_and_api_alive")
    (WORK / "proxy-origin.yaml").write_text(origin, encoding="utf-8")
    compose("restart","proxy-origin")
    wait_connected({"proxy-client":2})
    assert peers(search("proxy-client",query="proxy-only-check"))=={key}
    assert started_at("proxy-client")==client_started
    passed("proxy_policy_recovery_same_process")


def main():
    started = time.monotonic()
    prepare()
    try:
        print(f"独立した検証環境をビルド: {PROJECT}", flush=True)
        compose("build")
        compose("run", "--rm", "dictionary")
        keys = {}
        for name in "pqabc":
            keys[name] = compose("run", "--rm", "--no-deps", name, "fws", "keygen", "-out", "/data/identity.key").stdout.strip()
            ingest = json.loads(compose("run", "--rm", "--no-deps", name, "fws", "ingest", "-config", f"/etc/fws/{name}.yaml", "-file", "/seed.jsonl").stdout)
            assert ingest["records"] == (78 if name=="q" else 54) and ingest["peer_id"] == keys[name], ingest
        passed("cli_keygen_ingest_fresh_volumes")
        compose("up", "-d")
        statuses = wait_connected({"p": 3, "q": 3, "a": 2, "b": 1, "c": 1})
        ids = {n: s["peer_id"] for n, s in statuses.items()}
        assert keys == ids, (keys, ids)
        r = search()
        assert peers(r) == set(ids.values()), r
        assert r["complete"] and not r["partial"] and r["coverage"] == "bounded", r
        passed("five_indexes_and_complete")

        r = search("b", "-hops", "0")
        assert peers(r) == {ids[n] for n in ("a", "b", "p")}, r
        r = search("p", "-hops", "0")
        assert peers(r) == {ids[n] for n in ("a", "b", "p")}, r
        passed("private_and_public_origin_hops_zero")
        r = search("b", "-hops", "1")
        assert peers(r) == set(ids.values()), r
        for hit in r["hits"]:
            for source in hit["sources"]:
                if source["peer_id"] in {ids["q"], ids["c"]}:
                    assert source["via_hops"] == 1, r
        passed("via_hops_one")

        r = search(query="dedup-check")
        assert len(r["hits"]) == 1 and len(r["hits"][0]["sources"]) == 5, r
        assert "utm_source=" in r["hits"][0]["url"] and "#fragment" in r["hits"][0]["url"], r
        passed("url_dedup_preserves_display")
        # 5ピアが同じURLを1位で返しても、自分の索引と「それ以外」の1回分だけを数える（ADR-0009）。
        hit = r["hits"][0]
        assert all(s["rank"] == 1 and s["trusted"] == (s["peer_id"] == ids["a"]) for s in hit["sources"]), r
        assert abs(hit["score"] - 1.9 / 61) < 1e-9, r
        passed("untrusted_peers_count_once_per_url")
        r = search(query="canonical-check")
        assert len(r["hits"]) == 1 and len(r["hits"][0]["sources"]) == 5, r
        assert r["hits"][0]["canonical_url"] == "https://shared.test/canonical" and "/amp-" in r["hits"][0]["url"], r
        r = search("a", "-lang", "EN-us", query="regional-language-check")
        assert len(r["hits"]) == 1 and len(r["hits"][0]["sources"]) == 5 and r["hits"][0]["lang"] == "en-us", r
        passed("canonical_url_and_case_insensitive_language")
        r = search(query="mixed-language-check")
        assert len(r["hits"]) == 10 and peers(r) == set(ids.values()), r
        r = search("a", "-lang", "en", query="mixed-language-check")
        assert len(r["hits"]) == 5 and all(h["lang"] == "en" for h in r["hits"]), r
        passed("mixed_languages_and_unclassified")

        off = ["-f", str(ROOT / "deploy/compose/serve-disabled.yaml")]
        compose("up", "-d", "--no-deps", "c", extra=off)
        wait_connected({"c": 1})
        r = search()
        assert ids["c"] not in peers(r) and len(peers(r)) == 4, r
        r = search("c")
        assert peers(r) == set(ids.values()), r
        passed("serve_false_origin_own_index")
        compose("up", "-d", "--no-deps", "c")
        wait_connected({"c": 1})

        compose("pause", "b")
        try:
            r = search("a", "-timeout", "300ms")
            assert r["partial"] and not r["complete"] and r["stats"]["timed_out"] >= 1, r
            assert r["elapsed_ms"] < 800 and ids["b"] not in peers(r), r
            assert {ids[n] for n in ("a", "p", "q", "c")} <= peers(r), r
        finally:
            compose("unpause", "b")
        # 同じ接続上で次の検索が成功する（期限で共有WSを破壊しない）。
        assert peers(search()) == set(ids.values())
        deadline_metrics = {n: cli(n,"metrics") for n in "apq"}
        passed("deadline_and_shared_connection_survives")

        compose("stop", "q")
        compose("start", "q")
        wait_connected({"q": 3, "a": 2, "c": 1})
        assert peers(search()) == set(ids.values())
        passed("reconnect_persistent_identity")

        # P-Q-Rの実WS三角。AはPだけにつなぎ、Rまでのホップを確認する。
        p_cfg = (WORK / "p.yaml").read_text(encoding="utf-8").replace("  - url: ws://q:8443/ws", "  - url: ws://q:8443/ws\n  - url: ws://r:8443/ws")
        (WORK / "p-triangle.yaml").write_text(p_cfg, encoding="utf-8")
        q_cfg = (WORK / "q.yaml").read_text(encoding="utf-8") + "\npeers:\n  - url: ws://p:8443/ws\n  - url: ws://r:8443/ws\n"
        (WORK / "q-triangle.yaml").write_text(q_cfg, encoding="utf-8")
        a_cfg = (WORK / "a.yaml").read_text(encoding="utf-8").replace("  - url: ws://q:8443/ws\n", "")
        a_cfg += f"ranking:\n  trusted_peers:\n    - {ids['b']}\n"
        (WORK / "a-triangle.yaml").write_text(a_cfg, encoding="utf-8")
        r_cfg = (WORK / "p.yaml").read_text(encoding="utf-8").replace("ws://p:8443/ws", "ws://r:8443/ws")
        (WORK / "r.yaml").write_text(r_cfg, encoding="utf-8")
        (WORK / "r.jsonl").write_text(json.dumps({"url":"https://r.test/", "title":"R network-check", "lang":"en"})+"\n", encoding="utf-8")
        services = {n: {"volumes": [f"{(WORK / (n+'-triangle.yaml')).as_posix()}:/etc/fws/{n}.yaml:ro"]} for n in "pqa"}
        services["r"] = {"image":"fws-mvp:local", "init":True, "command":["fwsd","-config","/etc/fws/r.yaml"], "networks":["mesh"],
                         "volumes":[f"{(WORK / 'r.yaml').as_posix()}:/etc/fws/r.yaml:ro",f"{(WORK / 'r.jsonl').as_posix()}:/seed.jsonl:ro","r-data:/data", "dictionary:/dictionary:ro"]}
        triangle = WORK / "triangle.json"
        triangle.write_text(json.dumps({"services":services,"volumes":{"r-data":{}}}), encoding="utf-8")
        global COMPOSE
        COMPOSE += ["-f", str(triangle)]
        compose("run", "--rm", "--no-deps", "r", "fws", "keygen", "-out", "/data/identity.key")
        compose("run", "--rm", "--no-deps", "r", "fws", "ingest", "-config", "/etc/fws/r.yaml", "-file", "/seed.jsonl")
        compose("up", "-d")
        triangle_status = wait_connected({"p":4,"q":3,"r":2,"a":1,"b":1,"c":1})
        ids["r"] = triangle_status["r"]["peer_id"]
        r = search("a", "-hops", "1")
        assert peers(r) == set(ids.values()), r
        for hit in r["hits"]:
            for source in hit["sources"]:
                if source["peer_id"] == ids["r"]:
                    assert source["via_hops"] == 1, r
        hit = search("a", query="dedup-check")["hits"][0]
        assert {s["peer_id"] for s in hit["sources"] if s["trusted"]} == {ids["a"], ids["b"]}, hit
        assert abs(hit["score"] - 2.9 / 61) < 1e-9, hit
        passed("trusted_peer_from_config_keeps_own_vote")
        r = search("a", "-hops", "2")
        assert r["complete"] and not r["partial"] and r["stats"]["duplicates"] >= 1, r
        logs = compose("logs", "--no-log-prefix", "p", "q", "r").stdout
        starts = []
        for line in logs.splitlines():
            try:
                item = json.loads(line)
            except json.JSONDecodeError:
                continue
            if item.get("query_id") == r["query_id"] and item.get("msg") == "検索開始":
                starts.append(item["peer_id"])
        assert sorted(starts) == sorted(ids[n] for n in "pqr"), starts
        passed("real_ws_triangle_single_search_and_dup")

        # AはPだけに接続。Qの24件が1-hit/frameでPを経由し、1子から24通届く。
        r = search("a", "-top-k", "50", query="burst-check")
        assert len(r["hits"])==24 and peers(r)=={ids["q"]} and r["complete"] and not r["partial"],r
        passed("one_child_twenty_four_result_frames")

        metrics = {n: cli(n,"metrics") for n in "apqr"}
        assert samples(metrics["a"],"fws_query_sent_total") >= 2
        assert sum(samples(m,"fws_query_timeouts_total") for m in deadline_metrics.values()) >= 1
        assert sum(samples(m,"fws_query_duplicates_total") for m in metrics.values()) >= 1
        assert samples(metrics["a"],"fws_query_duration_seconds_count") >= 1
        passed("metrics_numeric_values")
        proxy_e2e()
        evidence = {"passed":True,"project":PROJECT,"elapsed_seconds":round(time.monotonic()-started,2),"nodes":ids,"checks":CHECKS,"protocol_version":"3.0","source_sha256":source_digest()}
        (ROOT / ".tmp" / "e2e-result.json").write_text(json.dumps(evidence,ensure_ascii=False,indent=2),encoding="utf-8")
        (WORK / "result.json").write_text(json.dumps(evidence,ensure_ascii=False,indent=2),encoding="utf-8")
    except Exception:
        print(compose("logs","--tail","50",check=False).stdout)
        raise
    finally:
        # UUID付きの今回作成したプロジェクトとvolumeだけを削除。既存環境には触れない。
        if os.environ.get("FWS_E2E_KEEP") != "1":
            compose("down","-v","--remove-orphans",check=False)


if __name__ == "__main__":
    main()
