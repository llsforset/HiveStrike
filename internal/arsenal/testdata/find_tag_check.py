"""Checks of arsenal/exploits/find_tag.py, run by a Go test.

It is given the directory of find_tag.py as its only argument and imports
nothing from the working directory.

The expected values were not written from how the helper is built: each is
the value beautifulsoup4 gave for the same expression on the same page.
"""
import sys

sys.path.insert(0, sys.argv[1])
from find_tag import find_all_tags, find_all_text, find_attr, find_tag  # noqa: E402

page = '''<html><head><META id="atlassian-token" name="atlassian-token" content="tok-123">
<style>input { color: red }</style></head>
<body><input name="other" value="1">
<INPUT class="a b" name="CRAFT_CSRF_TOKEN" value='csrf&amp;x'>
<div class="errorMessage">boom</div><div class="content-messages">m</div></body></html>'''

boxes = ('<div class="panel content-messages wide">Exception: <b>bold</b> and<br>lines</div>'
         '<div class="other">Exception: wrong class</div>'
         '<div class="content-messages errorMessage">Exception: both</div>'
         '<div class="content-messages">Exception: outer<div>inner</div>tail</div>'
         '<div class="content-messages">no exception word</div>')

checks = [
    # reading one attribute of the first tag that matches
    ("meta by id and name", find_attr(page, "meta", "content", id="atlassian-token", name="atlassian-token"), "tok-123"),
    ("first match wins", find_attr(page, "input", "value", name="CRAFT_CSRF_TOKEN"), "csrf&x"),
    ("tag name is case-insensitive", find_attr('<META id="atlassian-token" content="tok-123">', "meta", "content", id="atlassian-token"), "tok-123"),
    ("attribute names are case-insensitive", find_attr('<meta ID="atlassian-token" Content="tok-123">', "meta", "CONTENT", ID="atlassian-token"), "tok-123"),
    ("attribute values keep their case", find_attr('<meta id="Atlassian-Token" content="tok-123">', "meta", "content", id="Atlassian-Token"), "tok-123"),
    ("a list of values matches any", find_attr('<div class="errorMessage">x</div>', "div", "class", **{"class": ["content-messages", "errorMessage"]}), "errorMessage"),
    ("a class among several matches", find_attr('<div class="panel errorMessage wide">x</div>', "div", "class", **{"class": ["content-messages", "errorMessage"]}), "panel errorMessage wide"),
    ("no match is None", find_attr(page, "input", "value", name="absent"), None),
    ("a missing attribute is None", find_attr(page, "input", "id", name="CRAFT_CSRF_TOKEN"), None),
    ("an empty page is None", find_tag("", "input", name="x"), None),
    ("malformed markup is None", find_tag("<input name=", "input", name="x"), None),
    ("text inside style is not a tag", find_tag('<style><input name="x"></style>', "input", name="x"), None),
    # every tag that matches, in order
    ("every match in order", [t.get("name") for t in find_all_tags(page, "input")], ["other", "CRAFT_CSRF_TOKEN"]),
    ("every match by one of several classes", len(find_all_tags(boxes, "div", **{"class": ["content-messages", "errorMessage"]})), 4),
    # the text of every tag that matches
    ("text ends at the tag that closes the match", find_all_text(boxes, "div", **{"class": ["content-messages", "errorMessage"]})[0], "Exception:\nbold\nand\nlines"),
    ("a tag inside the match is a line break", find_all_text(boxes, "div", **{"class": ["content-messages", "errorMessage"]})[2], "Exception: outer\ninner\ntail"),
    ("whitespace inside a part is kept", find_all_text("<div class=\"errorMessage\">a   b\n c</div>", "div", **{"class": "errorMessage"}), ["a   b\n c"]),
    ("no match is an empty list", find_all_text("nothing", "div", **{"class": "errorMessage"}), []),
]

failed = 0
for label, got, want in checks:
    if got != want:
        failed += 1
        print("FAIL %s: got %r, want %r" % (label, got, want))
print("%d of %d checks passed" % (len(checks) - failed, len(checks)))
sys.exit(1 if failed else 0)
