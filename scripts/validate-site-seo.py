#!/usr/bin/env python3

import argparse
import json
import re
import sys
from datetime import date
from html.parser import HTMLParser
from pathlib import Path
from urllib.error import HTTPError
from urllib.parse import urljoin, urlparse
from urllib.request import Request, build_opener, HTTPRedirectHandler
from xml.etree import ElementTree


ROOT = Path(__file__).resolve().parents[1]
SITE = ROOT / "site"
CANONICAL_ORIGIN = "https://duckparq.com"
SITEMAP_NS = "http://www.sitemaps.org/schemas/sitemap/0.9"
SECURITY_HEADERS = {
    "Referrer-Policy": "strict-origin-when-cross-origin",
    "Strict-Transport-Security": "max-age=31536000; includeSubDomains",
    "X-Content-Type-Options": "nosniff",
    "X-Frame-Options": "DENY",
    "Permissions-Policy": "camera=(), microphone=(), geolocation=()",
}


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

    allowed = {
        f"{{{SITEMAP_NS}}}url",
        f"{{{SITEMAP_NS}}}loc",
        f"{{{SITEMAP_NS}}}lastmod",
    }
    assert not any(
        element.tag not in allowed and element is not root for element in root.iter()
    ), "sitemap contains foreign elements"
    return pages


def expected_redirects(pages: set[str]) -> dict[str, str]:
    rules = {}
    for page in sorted(pages):
        if page == "/":
            variants = ["/index.html", "/INDEX.HTML"]
        else:
            variants = [
                page.rstrip("/"),
                f"{page}index.html",
                page.rstrip("/").upper(),
                page.upper(),
                f"{page.upper()}INDEX.HTML",
            ]
        for source in variants:
            rules[source] = page
    return rules


def railway_redirects() -> dict[str, str]:
    rules = {}
    for line in (SITE / "_redirects").read_text().splitlines():
        line = line.strip()
        if not line or line.startswith("#"):
            continue
        parts = line.split()
        assert len(parts) == 3, f"invalid _redirects rule: {line}"
        source, target, status = parts
        assert status == "308!", f"_redirects rule must use forced 308!: {line}"
        assert source.startswith("/") and target.startswith("/"), (
            f"_redirects rule must use local paths: {line}"
        )
        assert source not in rules, f"duplicate _redirects source: {source}"
        rules[source] = target
    return rules


def railway_headers() -> dict[str, str]:
    lines = (SITE / "_headers").read_text().splitlines()
    assert lines and lines[0].strip() == "/*", "_headers must apply to all paths"
    headers = {}
    for raw in lines[1:]:
        line = raw.strip()
        if not line:
            continue
        name, separator, value = line.partition(": ")
        assert separator, f"invalid _headers line: {raw}"
        assert name not in headers, f"duplicate _headers entry: {name}"
        headers[name] = value
    return headers


def assert_railway_website() -> None:
    production = (ROOT / "deploy/railway/production.ts").read_text()
    site_config = production.split('service("duckparq-site"', 1)[1].split(
        "// Standalone demo service", 1
    )[0]
    assert 'builder: "RAILPACK"' in site_config, "marketing site must use RAILPACK"
    assert '"duckparq.com": {}' in site_config, (
        "marketing site must retain Railway Website custom-domain configuration"
    )

    makefile = (ROOT / "Makefile").read_text()
    assert (
        "railway up ./site --path-as-root --website --service duckparq-site "
        "--environment production"
    ) in makefile, "deploy:site must retain Railway Websites mode"


def assert_globals() -> set[str]:
    pages = canonical_pages()
    locations = sitemap_pages()
    assert set(locations) == pages, (
        f"sitemap mismatch; missing={sorted(pages - set(locations))}, "
        f"extra={sorted(set(locations) - pages)}"
    )

    redirects = railway_redirects()
    assert redirects == expected_redirects(pages), (
        f"_redirects mismatch; missing={sorted(expected_redirects(pages).keys() - redirects.keys())}, "
        f"extra={sorted(redirects.keys() - expected_redirects(pages).keys())}"
    )
    assert railway_headers() == SECURITY_HEADERS, "_headers security headers mismatch"
    assert_railway_website()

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
    try:
        return opener.open(Request(url, headers={"User-Agent": "duckparq-seo-check"}))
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

    for source, target in expected_redirects(pages).items():
        redirected = request(opener, f"{base_url}{source}")
        assert redirected.status == 308, (
            f"{source} returned {redirected.status}, want 308"
        )
        location = redirected.headers.get("Location")
        assert location, f"{source} redirect is missing Location"
        destination = urlparse(urljoin(f"{base_url}{source}", location))
        assert destination.path == target and not destination.query and not destination.fragment, (
            f"{source} redirected to {location}, want one hop to {target}"
        )

    missing = request(opener, f"{base_url}/definitely-missing/")
    assert missing.status == 404, f"missing page returned {missing.status}, want 404"
    assert missing.headers.get_content_type() == "text/html", (
        f"404 returned {missing.headers.get_content_type()}, want text/html"
    )
    parser = MetaParser()
    missing_body = missing.read().decode("utf-8", errors="replace")
    parser.feed(missing_body)
    robots_meta = {value.strip().lower() for value in parser.meta.get("robots", "").split(",")}
    assert "noindex" in robots_meta, "runtime 404 body must retain noindex metadata"
    assert "Page not found" in missing_body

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

    response = request(opener, f"{base_url}/styles.css")
    for header, value in SECURITY_HEADERS.items():
        assert response.headers.get(header) == value, (
            f"response header {header} = {response.headers.get(header)!r}, want {value!r}"
        )


def main() -> int:
    parser = argparse.ArgumentParser(
        description="Validate duckparq Railway Website SEO configuration"
    )
    parser.add_argument("--base-url", help="Also validate a deployed Railway Website")
    args = parser.parse_args()

    pages = assert_globals()
    if args.base_url:
        assert_runtime(args.base_url, pages)
    print(f"Railway Website SEO validation passed ({len(pages)} canonical public pages)")
    return 0


if __name__ == "__main__":
    try:
        raise SystemExit(main())
    except (
        AssertionError,
        IndexError,
        json.JSONDecodeError,
        ElementTree.ParseError,
        ValueError,
    ) as error:
        print(f"Site SEO validation failed: {error}", file=sys.stderr)
        raise SystemExit(1)
