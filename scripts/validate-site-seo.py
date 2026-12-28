#!/usr/bin/env python3

import argparse
import json
import re
import sys
from datetime import date
from html.parser import HTMLParser
from pathlib import Path
from urllib.error import HTTPError
from urllib.parse import urlparse
from urllib.request import Request, build_opener, HTTPRedirectHandler
from xml.etree import ElementTree


ROOT = Path(__file__).resolve().parents[1]
SITE = ROOT / "site"
CANONICAL_ORIGIN = "https://duckparq.com"
SITEMAP_NS = "http://www.sitemaps.org/schemas/sitemap/0.9"


class NoRedirect(HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


class MetaParser(HTMLParser):
    def __init__(self):
        super().__init__()
        self.meta = {}

    def handle_starttag(self, tag, attrs):
        values = dict(attrs)
        if tag == "meta" and values.get("name"):
            self.meta[values["name"].lower()] = values.get("content", "")


def canonical_pages() -> set[str]:
    pages = set()
    for index in SITE.rglob("index.html"):
        relative = index.relative_to(SITE).parent
        pages.add("/" if relative == Path(".") else f"/{relative.as_posix()}/")
    return pages


def sitemap_pages() -> list[str]:
    root = ElementTree.parse(SITE / "sitemap.xml").getroot()
    assert root.tag == f"{{{SITEMAP_NS}}}urlset", "sitemap root must be a namespaced urlset"

    pages = []
    for entry in root.findall(f"{{{SITEMAP_NS}}}url"):
        loc = entry.find(f"{{{SITEMAP_NS}}}loc")
        assert loc is not None and loc.text, "sitemap entries must have loc"
        parsed = urlparse(loc.text)
        assert (
            parsed.scheme == "https"
            and parsed.netloc == "duckparq.com"
            and parsed.path.startswith("/")
            and parsed.path.endswith("/")
            and not parsed.params
            and not parsed.query
            and not parsed.fragment
        ), f"non-canonical sitemap URL: {loc.text}"
        assert parsed.path not in pages, f"duplicate sitemap URL: {loc.text}"
        pages.append(parsed.path)

        modified = entry.find(f"{{{SITEMAP_NS}}}lastmod")
        if modified is not None:
            parsed_date = date.fromisoformat(modified.text or "")
            assert parsed_date <= date.today(), f"future sitemap lastmod: {modified.text}"

    assert not entry_tags_outside_schema(root), "sitemap contains foreign elements"
    return pages


def entry_tags_outside_schema(root: ElementTree.Element) -> bool:
    allowed = {
        f"{{{SITEMAP_NS}}}url",
        f"{{{SITEMAP_NS}}}loc",
        f"{{{SITEMAP_NS}}}lastmod",
    }
    return any(element.tag not in allowed and element is not root for element in root.iter())


def assert_globals() -> set[str]:
    pages = canonical_pages()
    locations = sitemap_pages()
    assert set(locations) == pages, (
        f"sitemap mismatch; missing={sorted(pages - set(locations))}, "
        f"extra={sorted(set(locations) - pages)}"
    )

    robots = (SITE / "robots.txt").read_text()
    sitemap_lines = [
        line.partition(":")[2].strip()
        for line in robots.splitlines()
        if line.lower().startswith("sitemap:")
    ]
    assert sitemap_lines == [f"{CANONICAL_ORIGIN}/sitemap.xml"], (
        "robots.txt must reference the canonical sitemap exactly once"
    )

    llms = (SITE / "llms.txt").read_text()
    internal_links = {
        urlparse(url).path
        for url in re.findall(rf"{re.escape(CANONICAL_ORIGIN)}/[^\s)>]*", llms)
    }
    assert pages <= internal_links, (
        f"llms.txt missing canonical pages: {sorted(pages - internal_links)}"
    )
    assert internal_links <= pages, (
        f"llms.txt contains non-public site paths: {sorted(internal_links - pages)}"
    )

    parser = MetaParser()
    parser.feed((SITE / "404.html").read_text())
    robots_meta = {value.strip().lower() for value in parser.meta.get("robots", "").split(",")}
    assert "noindex" in robots_meta, "404.html must have noindex metadata"

    manifest = json.loads((SITE / "site.webmanifest").read_text())
    for required in ("id", "name", "short_name", "description", "start_url", "scope", "icons"):
        assert manifest.get(required), f"manifest missing {required}"
    assert manifest["id"] == "/" and manifest["start_url"] == "/" and manifest["scope"] == "/"
    assert manifest.get("display") in {"standalone", "minimal-ui", "fullscreen", "browser"}
    assert re.fullmatch(r"#[0-9A-Fa-f]{6}", manifest.get("theme_color", ""))
    assert re.fullmatch(r"#[0-9A-Fa-f]{6}", manifest.get("background_color", ""))
    for icon in manifest["icons"]:
        path = icon.get("src", "")
        assert path.startswith("/") and (SITE / path.lstrip("/")).is_file(), (
            f"manifest icon does not exist: {path}"
        )
        assert icon.get("sizes") and icon.get("type") == "image/png"
    return pages


def request(opener, url: str):
    request_obj = url if isinstance(url, Request) else Request(
        url, headers={"User-Agent": "duckparq-seo-check"}
    )
    try:
        return opener.open(request_obj)
    except HTTPError as error:
        return error


def assert_runtime(base_url: str, pages: set[str]) -> None:
    base_url = base_url.rstrip("/")
    opener = build_opener(NoRedirect)

    for path in sorted(pages):
        response = request(opener, f"{base_url}{path}")
        assert response.status == 200, f"{path} returned {response.status}, want 200"
        assert response.headers.get_content_type() == "text/html", (
            f"{path} returned {response.headers.get_content_type()}, want text/html"
        )
        if path != "/":
            slashless = path.rstrip("/")
            redirected = request(opener, f"{base_url}{slashless}")
            assert redirected.status in {301, 308}, (
                f"{slashless} returned {redirected.status}, want one canonical redirect"
            )
            assert redirected.headers["Location"] == f"{CANONICAL_ORIGIN}{path}", (
                f"{slashless} redirected to {redirected.headers.get('Location')}, want {path}"
            )
            uppercase = request(opener, f"{base_url}{path.upper()}")
            assert uppercase.status in {301, 308}, (
                f"{path.upper()} returned {uppercase.status}, want canonical redirect"
            )
            assert uppercase.headers["Location"] == f"{CANONICAL_ORIGIN}{path}", (
                f"{path.upper()} redirected to {uppercase.headers.get('Location')}, "
                f"want {CANONICAL_ORIGIN}{path}"
            )

    index_page = request(opener, f"{base_url}/compare/index.html")
    assert index_page.status in {301, 308}, (
        f"/compare/index.html returned {index_page.status}, want one canonical redirect"
    )
    assert index_page.headers["Location"] == f"{CANONICAL_ORIGIN}/compare/"

    uppercase_index = request(opener, f"{base_url}/COMPARE/INDEX.HTML")
    assert uppercase_index.status in {301, 308}
    assert uppercase_index.headers["Location"] == f"{CANONICAL_ORIGIN}/compare/"
    uppercase_root_index = request(opener, f"{base_url}/INDEX.HTML")
    assert uppercase_root_index.status in {301, 308}
    assert uppercase_root_index.headers["Location"] == f"{CANONICAL_ORIGIN}/"

    for host in ("www.duckparq.com", "DUCKPARQ-SITE.UP.RAILWAY.APP"):
        alternate = request(
            opener,
            Request(
                f"{base_url}/compare",
                headers={"Host": host, "User-Agent": "duckparq-seo-check"},
            ),
        )
        assert alternate.status in {301, 308}
        assert alternate.headers["Location"] == "https://duckparq.com/compare/", (
            f"{host} redirect had a chain or wrong target: "
            f"{alternate.headers.get('Location')}"
        )

    uppercase_host = request(
        opener,
        Request(
            f"{base_url}/compare/",
            headers={"Host": "DUCKPARQ.COM", "User-Agent": "duckparq-seo-check"},
        ),
    )
    assert uppercase_host.status == 200, (
        f"uppercase canonical host returned {uppercase_host.status}, want 200"
    )

    missing = request(opener, f"{base_url}/definitely-missing/")
    assert missing.status == 404, f"missing page returned {missing.status}, want 404"
    assert "noindex" in (missing.headers.get("X-Robots-Tag") or "").lower()
    assert "Page not found".encode().lower() in missing.read().lower()

    for path in ("/404.html", "/Caddyfile", "/Dockerfile", "/.dockerignore"):
        hidden = request(opener, f"{base_url}{path}")
        assert hidden.status == 404, f"non-public file {path} returned {hidden.status}, want 404"

    expected_types = {
        "/robots.txt": "text/plain",
        "/sitemap.xml": "application/xml",
        "/llms.txt": "text/plain",
        "/site.webmanifest": "application/manifest+json",
        "/styles.css": "text/css",
        "/duckparq-logo-dark.svg": "image/svg+xml",
    }
    for path, content_type in expected_types.items():
        response = request(opener, f"{base_url}{path}")
        assert response.status == 200, f"{path} returned {response.status}"
        assert response.headers.get_content_type() == content_type, (
            f"{path} returned {response.headers.get_content_type()}, want {content_type}"
        )

    css = request(
        opener,
        Request(
            f"{base_url}/styles.css",
            headers={
                "Accept-Encoding": "gzip",
                "User-Agent": "duckparq-seo-check",
            },
        ),
    )
    assert css.headers.get("Content-Encoding") in {None, "gzip", "zstd"}
    for header in (
        "Cache-Control",
        "Referrer-Policy",
        "Strict-Transport-Security",
        "X-Content-Type-Options",
        "X-Frame-Options",
        "Permissions-Policy",
    ):
        assert css.headers.get(header), f"missing response header {header}"


def main() -> int:
    parser = argparse.ArgumentParser(description="Validate duckparq public-site SEO configuration")
    parser.add_argument("--base-url", help="Also validate a running site server")
    args = parser.parse_args()

    pages = assert_globals()
    if args.base_url:
        assert_runtime(args.base_url, pages)
    print(f"Site SEO validation passed ({len(pages)} canonical public pages)")
    return 0


if __name__ == "__main__":
    try:
        raise SystemExit(main())
    except (AssertionError, json.JSONDecodeError, ElementTree.ParseError, ValueError) as error:
        print(f"Site SEO validation failed: {error}", file=sys.stderr)
        raise SystemExit(1)
