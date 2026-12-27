"""署名の固定テストデータを、Goの実装とは独立に作る。

使い方: python scripts/manifest_vector.py > internal/protocol/testdata/manifest-v1.json
必要なもの: pip install cryptography
"""
import base64
import hashlib
import json
import struct
import sys

from cryptography.hazmat.primitives.asymmetric.ed25519 import Ed25519PrivateKey
from cryptography.hazmat.primitives.serialization import Encoding, PublicFormat


def number(n):
    return struct.pack(">I", n)


def text(s):
    raw = s.encode("utf-8")
    return number(len(raw)) + raw


def items(values):
    return number(len(values)) + b"".join(text(v) for v in values)


def b64(raw):
    return base64.b64encode(raw).decode("ascii")


seed = bytes(range(32))  # 試験専用。実際のピアでは使わない。
key = Ed25519PrivateKey.from_private_bytes(seed)
public = key.public_key().public_bytes(Encoding.Raw, PublicFormat.Raw)
query = {"query_id": "01K6PMAAAA0000000000000000", "q": "分散 Web 検索 <&>", "top_k": 20,
         "filters": {"lang": ["ja", "en"], "categories": ["/Computers"]}}
hits = [
    {"url": "https://example.com/post?b=2&a=1", "canonical_url": "https://example.com/post?a=1&b=2",
     "title": "分散検索の<題名>", "description": "改行\nと\"引用\"と絵文字🔎", "rank": 1, "lang": "ja",
     "categories": ["/Computers/Programming/Go", "/Computers/Internet/P2P"]},
    {"url": "https://example.com/plain", "title": "Plain", "description": "", "rank": 2},
]
condition = hashlib.sha256(b"fws/query/v1\0" + text(query["q"]) + number(query["top_k"])
                           + items(query["filters"]["lang"]) + items(query["filters"]["categories"])).digest()
hashes = [hashlib.sha256(b"fws/result-hit/v1\0" + number(h["rank"]) + text(h["url"]) + text(h.get("canonical_url", ""))
                         + text(h["title"]) + text(h["description"]) + text(h.get("lang", ""))
                         + items(h.get("categories", []))).digest() for h in hits]
payload = (b"fws/result-manifest/v1\0" + text(query["query_id"]) + condition + public
           + number(len(hashes)) + b"".join(hashes))
out = {"seed_hex": seed.hex(), "from": "ed25519:" + b64(public), "query": query, "hits": hits,
       "query_hash_hex": condition.hex(), "payload_sha256_hex": hashlib.sha256(payload).hexdigest(),
       "manifest": {"hashes": [b64(h) for h in hashes], "sig": b64(key.sign(payload))}}
sys.stdout.reconfigure(encoding="utf-8", newline="\n")
json.dump(out, sys.stdout, ensure_ascii=False, indent=2)
print()
