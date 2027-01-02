#!/usr/bin/env python3
"""プラグインの作り直しが、自分で作ったもの以外に触れないことを確かめる。"""
import contextlib
import io
import pathlib
import sys
import tempfile

import build_plugins


def run(root, *args):
    build_plugins.ROOT, sys.argv = root, ["build_plugins.py", *args]
    with contextlib.redirect_stderr(io.StringIO()):
        try:
            build_plugins.main()
        except SystemExit as e:
            return e.code
    return None


with tempfile.TemporaryDirectory() as d:
    root = pathlib.Path(d)
    skill = root / "skills" / build_plugins.SKILL
    skill.mkdir(parents=True)
    (root / "LICENSE").write_text("license")
    (skill / "SKILL.md").write_text("skill")
    (skill / "old.md").write_text("old")
    mine = [root / "plugins/mine/plugin.json", root / "plugins/flooding-web-search/memo.txt", root / ".claude-plugin/note.txt"]
    for path in mine:
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text("mine")
    assert run(root, "--check"), "作る前なのに、新しいと答えた"
    assert run(root) is None and run(root, "--check") is None
    made = root / "plugins/flooding-web-search/skills/flooding-web-search/old.md"
    assert made.is_file()
    (skill / "old.md").unlink()
    assert run(root, "--check"), "要らないファイルに気付かない"
    assert run(root) is None and run(root, "--check") is None
    assert not made.exists(), "前に作ったファイルが残る"
    assert all(path.read_text() == "mine" for path in mine), "自分で作っていないファイルに触れた"
    (root / build_plugins.RECORD).write_text('["plugins/../LICENSE"]')
    assert run(root), "外のファイルを消そうとした"
    assert (root / "LICENSE").is_file()
print("プラグインの作り直しの試験に合格")
