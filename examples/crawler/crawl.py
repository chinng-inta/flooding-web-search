#!/usr/bin/env python3
"""1つのサイトを巡回し、fws ingestに渡せるJSONLを作る例。Python 3.10以上、追加のパッケージは不要。

  python crawl.py https://www.example.com/ --agent "my-crawler/1.0 (+https://www.example.net/bot)" --out records.jsonl

本文は保存しない。使い方と注意は docs/crawl-and-ingest.md を参照。
"""
import argparse
from collections import deque
from datetime import datetime, timezone
from html.parser import HTMLParser
from http.client import HTTPException
import json
import re
import string
import sys
import time
import urllib.error
import urllib.request
from urllib.parse import quote, unquote, urldefrag, urljoin, urlsplit

MAX_BYTES = 2 * 1024 * 1024
MAX_ROBOTS_BYTES = 500 * 1024
MAX_REDIRECTS = 5
MAX_DELAY = 3600
UNRESERVED = set(string.ascii_letters + string.digits + "-._~")


def clip(text, limit):
    """空白をまとめ、UTF-8でlimitバイト以下にする。"""
    return " ".join(text.split()).encode("utf-8", "ignore")[:limit].decode("utf-8", "ignore")


class Robots:
    """robots.txt（RFC 9309）。最も長く一致した規則に従い、同じ長さなら許可を優先する。"""

    def __init__(self, text, agent):
        token = re.match(r"[A-Za-z_-]*", agent)[0].lower()
        groups, names, rules = [], [], None
        for line in text.lstrip("\ufeff").splitlines():
            key, colon, value = line.split("#", 1)[0].partition(":")
            key, value = key.strip().lower(), value.strip()
            if not colon:
                continue
            if key == "user-agent":
                if rules is not None or not names:
                    names, rules = [], None
                    groups.append((names, []))
                names.append(value.lower())
            elif key in ("allow", "disallow", "crawl-delay") and groups:
                rules = groups[-1][1]
                rules.append((key, value))
        mine = [r for n, r in groups if token and token in n] or [r for n, r in groups if "*" in n]
        self.rules, self.delay = [], 0.0
        for key, value in (rule for r in mine for rule in r):
            if key == "crawl-delay":
                try:
                    self.delay = max(self.delay, float(value))
                except ValueError:
                    pass
            elif value:
                self.rules.append((len(value), key == "allow", self.pattern(value)))

    @staticmethod
    def escape(path):
        # %を使った表記のゆれと、非ASCII文字の表記をそろえる。
        path = quote(path, safe="%/?:@!$&'()*+,;=-._~[]")
        return re.sub(r"%[0-9a-fA-F]{2}", lambda m: unquote(m[0]) if unquote(m[0]) in UNRESERVED else m[0].upper(), path)

    @classmethod
    def pattern(cls, value):
        end = value.endswith("$")
        parts = [re.escape(cls.escape(p)) for p in (value[:-1] if end else value).split("*")]
        return re.compile(".*".join(parts) + ("$" if end else ""), re.S)

    def allowed(self, url):
        parts = urlsplit(url)
        path = self.escape((parts.path or "/") + ("?" + parts.query if parts.query else ""))
        hits = [(length, allow) for length, allow, pattern in self.rules if pattern.match(path)]
        return max(hits)[1] if hits else True


class Page(HTMLParser):
    def __init__(self):
        super().__init__(convert_charrefs=True)
        self.title, self.description, self.lang, self.canonical = "", "", "", ""
        self.links, self.robots, self.base = [], set(), ""
        self.in_title = self.title_done = False

    def handle_starttag(self, tag, attrs):
        a = {k: v or "" for k, v in attrs}
        if tag == "html":
            self.lang = a.get("lang", "").strip()
        elif tag == "title":
            self.in_title = not self.title_done
        elif tag == "base" and not self.base:
            self.base = a.get("href", "").strip()
        elif tag == "meta":
            name = a.get("name", "").strip().lower()
            if name == "description":
                self.description = self.description or a.get("content", "")
            elif name == "robots":
                self.robots |= directives(a.get("content", ""))
        elif tag == "link" and "canonical" in a.get("rel", "").lower().split():
            self.canonical = self.canonical or a.get("href", "").strip()
        elif tag == "a" and a.get("href") and "nofollow" not in a.get("rel", "").lower().split():
            self.links.append(a["href"].strip())

    def handle_endtag(self, tag):
        if tag == "title" and self.in_title:
            self.in_title, self.title_done = False, True

    def handle_data(self, data):
        if self.in_title:
            self.title += data


def directives(value):
    found = {v.strip().lower() for v in value.split(",")}
    return found | {"noindex", "nofollow"} if "none" in found else found


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, *args):
        return None  # 転送先もrobots.txtとサイトの範囲を確かめるため、自動では追わない。


class Crawler:
    def __init__(self, start, agent, delay, timeout):
        self.agent, self.delay, self.timeout = agent, delay, timeout
        self.origin = urlsplit(start)[:2]
        self.opener = urllib.request.build_opener(NoRedirect)
        self.last = None

    def get(self, url, limit):
        """（状態コード, ヘッダ, 本文）を返す。前の取得からdelay秒以上空ける。"""
        if self.last is not None:
            time.sleep(max(0, self.last + self.delay - time.monotonic()))
        request = urllib.request.Request(url, headers={"User-Agent": self.agent, "Accept": "text/html, text/plain;q=0.5"})
        try:
            with self.opener.open(request, timeout=self.timeout) as response:
                return response.status, response.headers, response.read(limit + 1)
        except urllib.error.HTTPError as error:
            with error:
                return error.code, error.headers, b""
        finally:
            self.last = time.monotonic()

    def load_robots(self):
        url = "{}://{}/robots.txt".format(*self.origin)
        for _ in range(MAX_REDIRECTS + 1):
            status, headers, body = self.get(url, MAX_ROBOTS_BYTES)
            if status in (301, 302, 303, 307, 308) and headers.get("Location"):
                url = urljoin(url, headers["Location"])
                if urlsplit(url).scheme not in ("http", "https"):
                    break
                continue
            if status == 200:
                self.robots = Robots(body[:MAX_ROBOTS_BYTES].decode("utf-8", "replace"), self.agent)
                self.delay = max(self.delay, self.robots.delay)
                if not self.delay <= MAX_DELAY:
                    raise RuntimeError(f"robots.txtのCrawl-delayが長すぎるため中止します: {self.delay}秒")
                return
            if 400 <= status < 500 and status != 429:
                self.robots = Robots("", self.agent)  # robots.txtがないサイト
                return
            break
        raise RuntimeError(f"robots.txtを確認できないため中止します: {url} (HTTP {status})")

    def inside(self, url):
        return urlsplit(url)[:2] == self.origin

    def run(self, start, limit):
        queue, seen, done = deque([start]), {start}, set()
        fetched = 0

        def add(url):
            if self.inside(url) and url not in seen and len(url.encode()) <= 8192:
                seen.add(url)
                queue.append(url)

        while queue and fetched < limit:
            url = queue.popleft()
            if not self.robots.allowed(url):
                print(f"対象外（robots.txt） {url}", file=sys.stderr)
                continue
            fetched += 1
            try:
                status, headers, body = self.get(url, MAX_BYTES)
            except (OSError, ValueError, HTTPException) as error:
                print(f"失敗 {url}: {error}", file=sys.stderr)
                continue
            if status in (429, 503):
                raise RuntimeError(f"相手のサーバーが混雑を知らせたため中止します: {url} (HTTP {status})")
            if 300 <= status < 400 and headers.get("Location"):
                target = absolute(url, headers["Location"])
                if target:
                    add(target)
                continue
            if status != 200 or headers.get_content_type() not in ("text/html", "application/xhtml+xml") or len(body) > MAX_BYTES:
                print(f"対象外（HTTP {status}, {headers.get_content_type()}, {len(body)}バイト） {url}", file=sys.stderr)
                continue
            page = parse(body, headers)
            flags = page.robots | {d for v in headers.get_all("X-Robots-Tag", []) for d in directives(v)}
            base = absolute(url, page.base) or url
            if "nofollow" not in flags:
                for link in page.links:
                    target = absolute(base, link)
                    if target:
                        add(target)
            if "noindex" in flags:
                print(f"対象外（noindex） {url}", file=sys.stderr)
                continue
            record = make_record(url, base, page)
            key = record and record.get("canonical_url", url)
            if record and key not in done:
                done.add(key)
                yield record


def absolute(base, link):
    try:
        url = urldefrag(urljoin(base, link))[0]
        parts = urlsplit(url)
        if parts.scheme not in ("http", "https") or not parts.hostname or parts.username is not None:
            return ""
        host = parts.hostname if parts.hostname.isascii() else parts.hostname.encode("idna").decode()
        host = f"[{host}]" if ":" in host else host
        if parts.port and parts.port != {"http": 80, "https": 443}[parts.scheme]:
            host += f":{parts.port}"
        path = quote((parts.path or "/") + ("?" + parts.query if parts.query else ""), safe="%/?:@!$&'()*+,;=-._~[]")
        return f"{parts.scheme}://{host}{path}"
    except ValueError:
        return ""


def parse(body, headers):
    match = re.search(rb"<meta[^>]+charset\s*=\s*[\"']?\s*([\w-]+)", body[:4096], re.I)
    charset = headers.get_content_charset() or (match and match[1].decode()) or "utf-8"
    try:
        text = body.decode(charset, "replace")
    except LookupError:
        text = body.decode("utf-8", "replace")
    page = Page()
    page.feed(text)
    return page


def make_record(url, base, page):
    title = clip(page.title, 4096)
    if not title:
        return None
    record = {"url": url, "title": title, "description": clip(page.description, 1024),
              "fetched_at": datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")}
    canonical = page.canonical and absolute(base, page.canonical)
    if canonical and urlsplit(canonical)[:2] == urlsplit(url)[:2]:
        record["canonical_url"] = canonical
    if re.fullmatch(r"[A-Za-z]{2,8}(-[A-Za-z0-9]{1,8})*", page.lang) and len(page.lang) <= 512:
        record["lang"] = page.lang
    return record


def main():
    sys.stderr.reconfigure(errors="backslashreplace")
    parser = argparse.ArgumentParser(description="1つのサイトを巡回し、fws ingest用のJSONLを作る")
    parser.add_argument("start", help="最初に取得するURL。同じスキームとホストのページだけをたどる")
    parser.add_argument("--agent", required=True, help='名乗る名前と連絡先。例: "my-crawler/1.0 (+https://www.example.net/bot)"')
    parser.add_argument("--out", required=True, help="書き出すJSONL。既存のファイルは上書きする")
    parser.add_argument("--limit", type=int, default=50, help="取得するページ数の上限（既定50）")
    parser.add_argument("--delay", type=float, default=5, help="取得の間隔の秒数。1以上（既定5）")
    parser.add_argument("--timeout", type=float, default=20, help="1回の取得を待つ秒数（既定20）")
    parser.add_argument("--category", action="append", default=[], help="全件に付ける分類。例: /Technology/AI。複数指定できる")
    parser.add_argument("--no-description", action="store_true", help="説明文を入れない")
    args = parser.parse_args()
    start = absolute(args.start, "")
    if not start:
        parser.error("startはhttpかhttpsのURLにしてください")
    if not re.match(r"[A-Za-z_-]+", args.agent) or not args.agent.isascii() or not args.agent.isprintable():
        parser.error("--agentは英字で始まるASCII文字にしてください")
    if not args.delay >= 1 or args.limit < 1:
        parser.error("--delayと--limitは1以上にしてください")
    if any(not c.startswith("/") for c in args.category):
        parser.error("--categoryは/で始めてください")
    crawler = Crawler(start, args.agent, args.delay, args.timeout)
    count = 0
    try:
        crawler.load_robots()
        with open(args.out, "w", encoding="utf-8", newline="\n") as out:
            for record in crawler.run(start, args.limit):
                if args.no_description:
                    record["description"] = ""
                if args.category:
                    record["categories"] = [{"path": c, "p": 1} for c in args.category]
                out.write(json.dumps(record, ensure_ascii=False) + "\n")
                out.flush()
                count += 1
    except (RuntimeError, OSError, ValueError, HTTPException) as error:
        print(f"エラー: {error}", file=sys.stderr)
        return 1
    finally:
        print(f"{count}件を書き出しました", file=sys.stderr)
    return 0


if __name__ == "__main__":
    sys.exit(main())
