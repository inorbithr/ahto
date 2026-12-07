#!/usr/bin/env python3
"""clean-json.py FILE: fail when a document the site will publish names an address, a home
or system path, or an email. Shared by speed-publish.sh and bench-publish.sh."""
import re, sys

text = open(sys.argv[1]).read()
assert not re.search(r"\b\d{1,3}(\.\d{1,3}){3}\b", text), "an address"
assert not re.search(r"/(Users|home|root|private|var)/", text), "a path"
assert "@" not in text, "an email"
