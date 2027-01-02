#!/usr/bin/env python3
"""AIエージェント用のプラグインをplugins/に作る。スキルの正本はskills/。

使い方: scripts/build_plugins.py          作り直す
        scripts/build_plugins.py --check  作り直しが要るかだけを確かめる
"""
import json
import pathlib
import sys

ROOT = pathlib.Path(__file__).resolve().parent.parent
SKILL = "flooding-web-search"
# プラグインの中身を変えたら上げる。上げないと、導入済みの人に更新が届かない。
VERSION = "0.2.0"
REPOSITORY = "https://github.com/chinng-inta/flooding-web-search"
# 1.0.0だけに対応したクライアントでも読めるよう、1.0.0の項目だけを使う。
SCHEMAS = "https://agent-plugins.org/schemas/1.0.0/"
SUMMARY = "参加型の分散Web検索を、自分のピアを通して使う。"

# name: (説明, 共通形式のMCPの設定, Claude CodeのMCPの設定, Claude Codeが導入時に尋ねる項目)
LOCAL = {"command": "fws", "args": ["mcp"]}
DOCKER = {"command": "docker", "args": ["exec", "-i", "fws-fws-1", "fws", "mcp"]}
# 作ったファイルの一覧。次に作り直すとき、ここにあるものだけを消してよい。
RECORD = "plugins/generated.json"
PLUGINS = {
    "flooding-web-search": (
        SUMMARY + "同じPCで動くfwsdと、PATHにあるfwsコマンドが必要。Search the web through your own flooding-web-search peer.",
        LOCAL, LOCAL, None),
    "flooding-web-search-docker": (
        SUMMARY + "同じPCで、deploy/quickstartのDockerの構成を動かしている場合に使う。For the Docker quickstart.",
        DOCKER, DOCKER, None),
    # 共通形式は、暗号化しないLANの接続と、導入時に秘密の値を尋ねることに対応しない。
    "flooding-web-search-remote": (
        SUMMARY + "別のPCのピアに、HTTPのMCPでつなぐ。For a peer on another computer.",
        None,
        {"type": "http", "url": "${user_config.url}", "headers": {"Authorization": "Bearer ${user_config.token}"}},
        {
            "url": {"type": "string", "title": "ピアのMCPのURL", "description": "例: http://192.0.2.10:8090/mcp", "required": True},
            "token": {"type": "string", "title": "合言葉", "description": "ピアのmcp.tokenの値", "sensitive": True, "required": True},
        }),
}


def dump(value):
    return (json.dumps(value, ensure_ascii=False, indent=2) + "\n").encode()


def build():
    """プラグインのファイルを、リポジトリからの相対パスと中身の対応で返す。"""
    files, entries = {}, []
    skill = ROOT / "skills" / SKILL
    for name, (description, portable, claude, options) in PLUGINS.items():
        base = f"plugins/{name}/"
        meta = {
            "name": name, "version": VERSION, "description": description, "author": {"name": "chinng-inta"},
            "homepage": REPOSITORY, "repository": REPOSITORY, "license": "AGPL-3.0-only",
            "keywords": ["search", "web-search", "p2p", "mcp"],
        }
        files[base + "plugin.json"] = dump({"$schema": SCHEMAS + "plugin.schema.json", **meta})
        if portable:
            files[base + "mcp.json"] = dump({"$schema": SCHEMAS + "mcp.schema.json", "mcpServers": {"fws": {"type": "stdio", **portable}}})
        files[base + ".claude-plugin/plugin.json"] = dump({**meta, "mcpServers": {"fws": claude}, **({"userConfig": options} if options else {})})
        files[base + "LICENSE"] = (ROOT / "LICENSE").read_bytes()
        for path in sorted(skill.rglob("*")):
            if path.is_file():
                files[f"{base}skills/{SKILL}/{path.relative_to(skill).as_posix()}"] = path.read_bytes()
        entries.append({"name": name, "source": f"./plugins/{name}", "description": description})
    files[".claude-plugin/marketplace.json"] = dump({
        "name": "flooding-web-search", "description": "flooding-web-searchをAIエージェントから使うためのプラグイン",
        "owner": {"name": "chinng-inta"}, "plugins": entries,
    })
    return files


def compare(root, files):
    """要らなくなったファイルと、作るか直すファイルを返す。前にこのスクリプトが作ったもの以外は、数えない。"""
    record = root / RECORD
    made = json.loads(record.read_bytes()) if record.is_file() else []
    for name in made:
        if not name.startswith(("plugins/", ".claude-plugin/")) or ".." in pathlib.PurePosixPath(name).parts:
            sys.exit(f"{RECORD}に、作るはずのないファイルがあります: {name}")
    extra = sorted(n for n in set(made) - files.keys() if (root / n).is_file())
    changed = sorted(n for n, body in files.items() if not (root / n).is_file() or (root / n).read_bytes() != body)
    return extra, changed


def main():
    files = build()
    files[RECORD] = dump(sorted(files))
    extra, changed = compare(ROOT, files)
    if "--check" in sys.argv[1:]:
        if extra or changed:
            sys.exit("plugins/が古い。scripts/build_plugins.pyを実行してください: " + ", ".join(extra + changed))
        return
    for name in extra:
        (ROOT / name).unlink()
    for name in changed:
        path = ROOT / name
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_bytes(files[name])


if __name__ == "__main__":
    main()
