"""crawl.pyの試験。手元のHTTPサーバーだけを使い、外部には接続しない。

  python examples/crawler/test_crawl.py
"""
import contextlib
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import io
import threading
import unittest

import crawl

AGENT = "test-crawler/1.0 (+https://example.test/bot)"


def html(body="", head="", title="T"):
    return 200, {"Content-Type": "text/html; charset=utf-8"}, f"<html lang=ja><head><title>{title}</title>{head}</head><body>{body}</body></html>"


@contextlib.contextmanager
def site(pages):
    hits = []

    class Handler(BaseHTTPRequestHandler):
        def do_GET(self):
            hits.append((self.path, self.headers["User-Agent"]))
            status, headers, body = pages.get(self.path, (404, {}, ""))
            self.send_response(status)
            for item in headers.items():
                self.send_header(*item)
            self.end_headers()
            self.wfile.write(body.encode())

        def log_message(self, *args):
            pass

    server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
    threading.Thread(target=server.serve_forever, daemon=True).start()
    try:
        yield f"http://127.0.0.1:{server.server_port}", hits
    finally:
        server.shutdown()
        server.server_close()


def crawled(base, limit=50, delay=0):
    crawler = crawl.Crawler(base + "/", AGENT, delay, 5)
    with contextlib.redirect_stderr(io.StringIO()):
        crawler.load_robots()
        return list(crawler.run(base + "/", limit))


class RobotsTest(unittest.TestCase):
    def test_rules(self):
        r = crawl.Robots("User-agent: *\nDisallow: /\n\nUser-agent: other\nUser-agent: Test-Crawler # me\nCrawl-delay: 7\n"
                         "Disallow: /a\nAllow: /a/ok\nDisallow: /*.pdf$\nDisallow: /%e3%81%82\nDisallow:\nDisallow: /q?x=\nDisallow: /%7Eme\n", AGENT)
        self.assertEqual(r.delay, 7)
        for path, want in (("/", True), ("/a/x", False), ("/a/ok/1", True), ("/x.pdf", False), ("/x.pdf?y", True),
                           ("/%E3%81%82", False), ("/q?x=1", False), ("/q", True), ("/~me/", False)):
            self.assertEqual(r.allowed("https://example.test" + path), want, path)

    def test_groups(self):
        self.assertFalse(crawl.Robots("User-agent: *\nDisallow: /x", AGENT).allowed("https://e.test/x"))
        self.assertTrue(crawl.Robots("User-agent: other\nDisallow: /", AGENT).allowed("https://e.test/x"))
        split = "User-agent: test-crawler\nDisallow: /x\nUser-agent: b\nDisallow: /y\nUser-agent: test-crawler\nDisallow: /z"
        r = crawl.Robots(split, AGENT)
        self.assertEqual([r.allowed("https://e.test/" + p) for p in "xyz"], [False, True, False])
        self.assertTrue(crawl.Robots("User-agent: *\nDisallow: /p\nAllow: /p", AGENT).allowed("https://e.test/p"))


class CrawlTest(unittest.TestCase):
    def test_crawl(self):
        pages = {
            "/robots.txt": (200, {}, "User-agent: *\nDisallow: /secret"),
            "/": html('<a href="/a#x">a</a><a href="/a">a</a><a href="/secret">s</a><a href="/noindex">n</a><a href="/header">h</a>'
                      '<a href="/moved">m</a><a href="/away">w</a><a href="/data.json">d</a><a href="/same">c</a>'
                      '<a href="/skip" rel="nofollow">f</a><a href="mailto:x@example.test">m</a><a href="http://[bad">b</a>'
                      '<a href="https://other.test/">o</a>', title="  最初の\n ページ "),
            "/a": html(head='<meta name="description" content="説明 &amp; 1"><link rel="canonical" href="/canon">'),
            "/same": html(head='<link rel="canonical" href="/canon">'),
            "/secret": html(title="secret"),
            "/noindex": html('<a href="/from-noindex">x</a>', '<meta name="robots" content="NOINDEX">'),
            "/from-noindex": html(head='<link rel="canonical" href="https://other.test/">'),
            "/header": (200, {"Content-Type": "text/html", "X-Robots-Tag": "none"}, "<title>x</title><a href=/skip2>"),
            "/moved": (302, {"Location": "/secret"}, ""),
            "/away": (301, {"Location": "http://localhost:1/"}, ""),
            "/data.json": (200, {"Content-Type": "application/json"}, "{}"),
        }
        with site(pages) as (base, hits):
            records = crawled(base)
        got = {r["url"][len(base):]: r for r in records}
        self.assertEqual(set(got), {"/", "/a", "/from-noindex"})
        self.assertEqual(got["/"]["title"], "最初の ページ")
        self.assertEqual(got["/a"]["description"], "説明 & 1")
        self.assertEqual(got["/a"]["canonical_url"], base + "/canon")
        self.assertNotIn("canonical_url", got["/from-noindex"])
        self.assertEqual(got["/a"]["lang"], "ja")
        paths = [p for p, _ in hits]
        self.assertEqual(paths[0], "/robots.txt")
        self.assertEqual(len(paths), len(set(paths)))
        self.assertFalse({"/secret", "/skip", "/skip2"} & set(paths))
        self.assertEqual({a for _, a in hits}, {AGENT})

    def test_limit(self):
        with site({"/": html('<a href="/a">a</a>'), "/a": html()}) as (base, hits):
            self.assertEqual(len(crawled(base, limit=1)), 1)
        self.assertEqual([p for p, _ in hits], ["/robots.txt", "/"])

    def test_delay(self):
        with site({"/": html()}) as (base, _):
            before = crawl.time.monotonic()
            crawled(base, delay=0.5)
            self.assertGreaterEqual(crawl.time.monotonic() - before, 0.5)

    def test_stops(self):
        for pages in ({"/robots.txt": (503, {}, ""), "/": html()}, {"/": (429, {}, "")},
                      {"/robots.txt": (200, {}, "User-agent: *\nCrawl-delay: 99999")}):
            with site(pages) as (base, hits), self.assertRaises(RuntimeError):
                crawled(base)
            self.assertLessEqual(len(hits), 2)

    def test_absolute(self):
        self.assertEqual(crawl.absolute("https://EXAMPLE.test/a/", "../b c?q=あ#f"), "https://example.test/b%20c?q=%E3%81%82")
        for bad in ("javascript:x", "https://user@example.test/", "http://e.test:x/"):
            self.assertEqual(crawl.absolute("https://e.test/", bad), "", bad)


if __name__ == "__main__":
    unittest.main()
