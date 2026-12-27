"""分類の一覧（taxonomy/categories.json）と docs/categories.md の一致を確かめる。

  python scripts/test_categories.py
"""
import json
from pathlib import Path
import re
import unittest

ROOT = Path(__file__).resolve().parent.parent
TAXONOMY = json.loads((ROOT / "taxonomy" / "categories.json").read_text(encoding="utf-8"))
PATHS = TAXONOMY["categories"]


class Taxonomy(unittest.TestCase):
    def test_paths(self):
        for path in PATHS:
            self.assertRegex(path, r"^(/[A-Z][A-Za-z]*){1,2}$")
            self.assertIn("/" + path.split("/")[1], PATHS)
        self.assertEqual(len({p.lower() for p in PATHS}), len(PATHS))
        self.assertEqual(sum(p.count("/") == 1 for p in PATHS), 18)

    def test_document_lists_the_same_paths(self):
        text = (ROOT / "docs" / "categories.md").read_text(encoding="utf-8")
        rows = re.findall(r"^\| `/(\w+)` \| .*? \| (.*?) \|$", text, re.M)
        listed = {f"/{top}" for top, _ in rows} | {f"/{top}/{c}" for top, sub in rows for c in re.findall(r"`(\w+)`", sub)}
        self.assertEqual(listed, set(PATHS))
        self.assertIn(f"版は`{TAXONOMY['version']}`", text)


if __name__ == "__main__":
    unittest.main()
